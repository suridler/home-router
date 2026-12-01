package webauth

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestInitializationLoginValidationAndReset(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "helper.sqlite")
	service, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	status, err := service.Status(ctx)
	if err != nil || status.Initialized {
		t.Fatalf("initial status = %#v, %v", status, err)
	}
	token, _, err := service.IssueInitialization(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.Initialize(ctx, "wrong", "admin", "long-test-password"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("wrong token error = %v", err)
	}
	session, err := service.Initialize(ctx, token, "admin", "long-test-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.Initialize(ctx, token, "admin", "long-test-password"); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("repeat initialize error = %v", err)
	}
	valid, err := service.Validate(ctx, session.Token, session.CSRFToken, true)
	if err != nil || !valid {
		t.Fatalf("session valid = %t, %v", valid, err)
	}
	valid, _ = service.Validate(ctx, session.Token, "wrong", true)
	if valid {
		t.Fatal("wrong CSRF token accepted")
	}
	if _, err = service.Login(ctx, "admin", "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong login error = %v", err)
	}
	second, err := service.Login(ctx, "admin", "long-test-password")
	if err != nil {
		t.Fatal(err)
	}
	resetToken, _, err := service.Reset(ctx)
	if err != nil || resetToken == "" {
		t.Fatalf("reset = %q, %v", resetToken, err)
	}
	for _, value := range []string{session.Token, second.Token} {
		if valid, _ = service.Validate(ctx, value, "", false); valid {
			t.Fatal("reset preserved session")
		}
	}
	status, err = service.Status(ctx)
	if err != nil || status.Initialized {
		t.Fatalf("reset status = %#v, %v", status, err)
	}
}

func TestCredentialsPersistAcrossOpen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "helper.sqlite")
	first, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	token, _, _ := first.IssueInitialization(ctx)
	session, err := first.Initialize(ctx, token, "router-admin", "another-test-password")
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close()
	second, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	status, err := second.Status(ctx)
	if err != nil || !status.Initialized || status.Login != "router-admin" {
		t.Fatalf("persisted status = %#v, %v", status, err)
	}
	if valid, err := second.Validate(ctx, session.Token, session.CSRFToken, true); err != nil || !valid {
		t.Fatalf("persisted session = %t, %v", valid, err)
	}
}

func TestLoginRateLimit(t *testing.T) {
	ctx := context.Background()
	service, err := Open(ctx, filepath.Join(t.TempDir(), "helper.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	token, _, _ := service.IssueInitialization(ctx)
	if _, err = service.Initialize(ctx, token, "admin", "long-test-password"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err = service.Login(ctx, "admin", "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d = %v", i, err)
		}
	}
	if _, err = service.Login(ctx, "admin", "long-test-password"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("rate limit error = %v", err)
	}
}
