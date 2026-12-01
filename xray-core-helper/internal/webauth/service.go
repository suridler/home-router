// Package webauth owns persistent browser credentials, initialization tokens,
// and sessions for the optional web panel.
package webauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"home-router/xray-core-helper/internal/sqliteopen"
)

const (
	InitializationTTL = 15 * time.Minute
	SessionTTL        = 7 * 24 * time.Hour
	MinLoginLength    = 3
	MaxLoginLength    = 64
	MinPasswordLength = 12
	MaxPasswordLength = 256
)

var (
	ErrAlreadyInitialized = errors.New("web authentication is already initialized")
	ErrNotInitialized     = errors.New("web authentication is not initialized")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrInvalidToken       = errors.New("invalid or expired token")
	ErrInvalidInput       = errors.New("invalid web authentication input")
	ErrRateLimited        = errors.New("too many login attempts")
)

type Status struct {
	Initialized bool
	Login       string
}

type Session struct {
	Token     string
	CSRFToken string
	ExpiresAt time.Time
}

type Service struct {
	db        *sql.DB
	now       func() time.Time
	mu        sync.Mutex
	failures  int
	lockUntil time.Time
}

func Open(ctx context.Context, path string) (*Service, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("web auth database path must be absolute")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return nil, fmt.Errorf("create web auth database directory: %w", err)
	}
	db, err := sqliteopen.Open(ctx, path, sqliteopen.Options{BusyTimeout: 5 * time.Second, WAL: true})
	if err != nil {
		return nil, fmt.Errorf("open web auth database: %w", err)
	}
	s := &Service{db: db, now: time.Now}
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS web_auth_account (singleton INTEGER PRIMARY KEY CHECK(singleton=1), login TEXT NOT NULL, password_hash TEXT NOT NULL, created_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS web_auth_initialization (singleton INTEGER PRIMARY KEY CHECK(singleton=1), token_hash BLOB NOT NULL, expires_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS web_auth_session (token_hash BLOB PRIMARY KEY, csrf_hash BLOB NOT NULL, expires_at INTEGER NOT NULL)`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("initialize web auth schema: %w", err)
		}
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("secure web auth database: %w", err)
	}
	return s, nil
}

func (s *Service) Close() error { return s.db.Close() }

func (s *Service) Status(ctx context.Context) (Status, error) {
	var login string
	err := s.db.QueryRowContext(ctx, `SELECT login FROM web_auth_account WHERE singleton=1`).Scan(&login)
	if errors.Is(err, sql.ErrNoRows) {
		return Status{}, nil
	}
	return Status{Initialized: err == nil, Login: login}, err
}

func (s *Service) IssueInitialization(ctx context.Context) (string, time.Time, error) {
	status, err := s.Status(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	if status.Initialized {
		return "", time.Time{}, ErrAlreadyInitialized
	}
	token, hash, err := randomSecret()
	if err != nil {
		return "", time.Time{}, err
	}
	expires := s.now().Add(InitializationTTL)
	_, err = s.db.ExecContext(ctx, `INSERT INTO web_auth_initialization(singleton,token_hash,expires_at) VALUES(1,?,?) ON CONFLICT(singleton) DO UPDATE SET token_hash=excluded.token_hash,expires_at=excluded.expires_at`, hash, expires.Unix())
	return token, expires, err
}

func (s *Service) Initialize(ctx context.Context, token, login, password string) (Session, error) {
	if !validLogin(login) || len(password) < MinPasswordLength || len(password) > MaxPasswordLength {
		return Session{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM web_auth_account`).Scan(&count); err != nil {
		return Session{}, err
	}
	if count != 0 {
		return Session{}, ErrAlreadyInitialized
	}
	var expected []byte
	var expiry int64
	if err = tx.QueryRowContext(ctx, `SELECT token_hash,expires_at FROM web_auth_initialization WHERE singleton=1`).Scan(&expected, &expiry); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Session{}, ErrInvalidToken
		}
		return Session{}, err
	}
	actual := sha256.Sum256([]byte(token))
	if !equalHash(actual[:], expected) || s.now().Unix() >= expiry {
		return Session{}, ErrInvalidToken
	}
	encoded, err := hashPassword(password)
	if err != nil {
		return Session{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO web_auth_account(singleton,login,password_hash,created_at) VALUES(1,?,?,?)`, login, encoded, s.now().Unix()); err != nil {
		return Session{}, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM web_auth_initialization`); err != nil {
		return Session{}, err
	}
	session, err := createSession(ctx, tx, s.now())
	if err != nil {
		return Session{}, err
	}
	if err = tx.Commit(); err != nil {
		return Session{}, err
	}
	return session, nil
}

func (s *Service) Login(ctx context.Context, login, password string) (Session, error) {
	s.mu.Lock()
	if s.now().Before(s.lockUntil) {
		s.mu.Unlock()
		return Session{}, ErrRateLimited
	}
	s.mu.Unlock()
	var storedLogin, encoded string
	err := s.db.QueryRowContext(ctx, `SELECT login,password_hash FROM web_auth_account WHERE singleton=1`).Scan(&storedLogin, &encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotInitialized
	}
	if err != nil {
		return Session{}, err
	}
	if storedLogin != login || !verifyPassword(encoded, password) {
		s.mu.Lock()
		s.failures++
		if s.failures >= 5 {
			s.lockUntil = s.now().Add(30 * time.Second)
			s.failures = 0
		}
		s.mu.Unlock()
		return Session{}, ErrInvalidCredentials
	}
	s.mu.Lock()
	s.failures = 0
	s.lockUntil = time.Time{}
	s.mu.Unlock()
	return createSession(ctx, s.db, s.now())
}

func (s *Service) Validate(ctx context.Context, token, csrf string, requireCSRF bool) (bool, error) {
	h := sha256.Sum256([]byte(token))
	var expectedCSRF []byte
	var expiry int64
	err := s.db.QueryRowContext(ctx, `SELECT csrf_hash,expires_at FROM web_auth_session WHERE token_hash=?`, h[:]).Scan(&expectedCSRF, &expiry)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if s.now().Unix() >= expiry {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM web_auth_session WHERE token_hash=?`, h[:])
		return false, nil
	}
	if requireCSRF {
		c := sha256.Sum256([]byte(csrf))
		if !equalHash(c[:], expectedCSRF) {
			return false, nil
		}
	}
	return true, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	h := sha256.Sum256([]byte(token))
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_auth_session WHERE token_hash=?`, h[:])
	return err
}

func (s *Service) Reset(ctx context.Context) (string, time.Time, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM web_auth_session`, `DELETE FROM web_auth_account`, `DELETE FROM web_auth_initialization`} {
		if _, err = tx.ExecContext(ctx, q); err != nil {
			return "", time.Time{}, err
		}
	}
	token, hash, err := randomSecret()
	if err != nil {
		return "", time.Time{}, err
	}
	expires := s.now().Add(InitializationTTL)
	if _, err = tx.ExecContext(ctx, `INSERT INTO web_auth_initialization(singleton,token_hash,expires_at) VALUES(1,?,?)`, hash, expires.Unix()); err != nil {
		return "", time.Time{}, err
	}
	if err = tx.Commit(); err != nil {
		return "", time.Time{}, err
	}
	return token, expires, nil
}

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func createSession(ctx context.Context, db execer, now time.Time) (Session, error) {
	if _, err := db.ExecContext(ctx, `DELETE FROM web_auth_session WHERE expires_at<=?`, now.Unix()); err != nil {
		return Session{}, err
	}
	token, tokenHash, err := randomSecret()
	if err != nil {
		return Session{}, err
	}
	csrf, csrfHash, err := randomSecret()
	if err != nil {
		return Session{}, err
	}
	expires := now.Add(SessionTTL)
	_, err = db.ExecContext(ctx, `INSERT INTO web_auth_session(token_hash,csrf_hash,expires_at) VALUES(?,?,?)`, tokenHash, csrfHash, expires.Unix())
	return Session{Token: token, CSRFToken: csrf, ExpiresAt: expires}, err
}
func randomSecret() (string, []byte, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	h := sha256.Sum256([]byte(token))
	return token, h[:], nil
}
func validLogin(v string) bool {
	if len(v) < MinLoginLength || len(v) > MaxLoginLength || strings.TrimSpace(v) != v {
		return false
	}
	for _, r := range v {
		if !(r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
			return false
		}
	}
	return true
}
func equalHash(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := range a {
		v |= a[i] ^ b[i]
	}
	return v == 0
}
func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash := argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
	return fmt.Sprintf("$argon2id$v=19$m=65536,t=3,p=2$%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(hash)), nil
}
func verifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != "v=19" {
		return false
	}
	var m uint32
	var t, p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	salt, e1 := base64.RawStdEncoding.DecodeString(parts[4])
	expected, e2 := base64.RawStdEncoding.DecodeString(parts[5])
	if e1 != nil || e2 != nil || m > 256*1024 || t > 10 || p > 8 {
		return false
	}
	return equalHash(argon2.IDKey([]byte(password), salt, uint32(t), m, p, uint32(len(expected))), expected)
}
