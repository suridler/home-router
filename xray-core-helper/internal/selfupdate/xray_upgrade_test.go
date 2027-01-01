package selfupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"home-router/xray-core-helper/internal/xrayservice"
)

func TestXrayArchiveChecksumAndVersionComparison(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	if got, err := xrayArchiveSHA256("MD5=bad\nSHA2-256= " + hash + "\nSHA2-512=other\n"); err != nil || got != hash {
		t.Fatalf("%s %v", got, err)
	}
	for _, s := range []string{"", "SHA2-512=" + hash, "SHA2-256=zz", "SHA2-256=" + strings.Repeat("a", 63)} {
		if _, err := xrayArchiveSHA256(s); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	for _, tt := range []struct {
		latest, current string
		want            bool
	}{{"v26.10.17", "26.3.27", true}, {"v26.10.17", "26.10.17", false}, {"v26.3.27", "26.10.17", false}, {"v26.10.17", "unknown", false}} {
		if got := xrayVersionNewer(tt.latest, tt.current); got != tt.want {
			t.Fatalf("%v: %t", tt, got)
		}
	}
}
func TestXrayBinaryExtractionRejectsMissingDuplicateAndSymlink(t *testing.T) {
	for _, kind := range []string{"valid", "missing", "duplicate", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			var buf bytes.Buffer
			writer := zip.NewWriter(&buf)
			header := &zip.FileHeader{Name: "xray"}
			header.SetMode(0755)
			if kind == "missing" {
				header.Name = "../xray"
			}
			if kind == "symlink" {
				header.SetMode(os.ModeSymlink | 0777)
			}
			f, _ := writer.CreateHeader(header)
			io.WriteString(f, "binary")
			if kind == "duplicate" {
				f, _ = writer.Create("xray")
				io.WriteString(f, "duplicate")
			}
			writer.Close()
			reader, _ := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
			target := filepath.Join(t.TempDir(), "candidate")
			hash, err := extractXrayBinary(reader, target)
			if kind == "valid" {
				if err != nil || len(hash) != 64 {
					t.Fatal(hash, err)
				}
			} else if err == nil {
				t.Fatal("invalid archive accepted")
			}
		})
	}
}
func TestReplaceXrayBinaryVerifiesHashBeforeChangingDestination(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "new"), filepath.Join(dir, "xray")
	os.WriteFile(source, []byte("new"), 0755)
	os.WriteFile(target, []byte("old"), 0750)
	if err := replaceXrayBinary(source, target, strings.Repeat("0", 64)); err == nil {
		t.Fatal("bad checksum accepted")
	}
	if raw, _ := os.ReadFile(target); string(raw) != "old" {
		t.Fatal("destination changed")
	}
	hash, _ := fileHash(source)
	if err := replaceXrayBinary(source, target, hash); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(target)
	if info.Mode().Perm() != 0750 {
		t.Fatal("mode changed")
	}
}
func coreUpgradeFixture(t *testing.T) (*lifecycleEnv, *XrayUpgrade, string) {
	t.Helper()
	env := newLifecycleEnv(t)
	dir := t.TempDir()
	binary, config, assets := filepath.Join(dir, "xray"), filepath.Join(dir, "config.json"), filepath.Join(dir, "assets")
	os.Mkdir(assets, 0755)
	os.WriteFile(binary, []byte("original binary"), 0755)
	os.WriteFile(config, []byte("original config"), 0600)
	env.e.XrayInstallation = func(context.Context) (xrayservice.Installation, error) {
		return xrayservice.Installation{Binary: binary, Config: config, AssetDir: assets}, nil
	}
	candidate := "#!/bin/sh\nexit 0\n"
	env.e.XrayDownload = func(_ context.Context, _ string, target string) (string, error) {
		if err := os.WriteFile(target, []byte(candidate), 0755); err != nil {
			return "", err
		}
		return fileHash(target)
	}
	s := &XrayUpgrade{ID: ID(), ActionID: ID(), Action: "apply", Version: "v26.10.17", PreviousVersion: "26.3.27", State: "launching", Stage: "launching", Binary: binary, Config: config, Assets: assets}
	if err := env.e.saveXrayUpgrade(s); err != nil {
		t.Fatal(err)
	}
	return env, s, candidate
}
func TestCoreUpgradeFailureOffersExplicitRecoveryWithoutAutomaticRestore(t *testing.T) {
	env, s, candidate := coreUpgradeFixture(t)
	env.runner.failWith = "restart xray.service"
	if err := env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID); err == nil {
		t.Fatal("restart failure ignored")
	}
	failed, err := env.e.xrayUpgradeState()
	if err != nil {
		t.Fatal(err)
	}
	if failed.State != "failed" || failed.Error != "xray_restart_failed" || !failed.BackupReady {
		t.Fatalf("%+v", failed)
	}
	if raw, _ := os.ReadFile(s.Binary); string(raw) != candidate {
		t.Fatal("automatic rollback occurred")
	}
	if raw, _ := os.ReadFile(s.Config); string(raw) != "original config" {
		t.Fatal("config changed")
	}
	if len(env.runner.calls) == 0 || env.runner.calls[len(env.runner.calls)-1] != "/usr/bin/systemctl start xray-core-helper.service" {
		t.Fatal("helper recovery not started")
	}
	// Explicit rollback: only the binary is restored, then both services return.
	env.runner.failWith = ""
	failed.State = "launching"
	failed.Action = "rollback"
	failed.ActionID = ID()
	env.e.saveXrayUpgrade(failed)
	if err = env.e.RunXrayUpgrade(context.Background(), failed.ID, failed.ActionID); err != nil {
		t.Fatal(err)
	}
	restored, _ := env.e.xrayUpgradeState()
	if restored.State != "rolled_back" {
		t.Fatal(restored.State)
	}
	if raw, _ := os.ReadFile(s.Binary); string(raw) != "original binary" {
		t.Fatal("not restored")
	}
	if raw, _ := os.ReadFile(s.Config); string(raw) != "original config" {
		t.Fatal("config changed")
	}
}
func TestCoreUpgradeValidationFailureLeavesBinaryAndRestartsHelper(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	env.e.XrayDownload = func(_ context.Context, _ string, path string) (string, error) {
		os.WriteFile(path, []byte("#!/bin/sh\nexit 23\n"), 0755)
		return fileHash(path)
	}
	if err := env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID); err == nil {
		t.Fatal("invalid config accepted")
	}
	state, _ := env.e.xrayUpgradeState()
	if state.BackupReady || state.Changed || state.Error != "xray_config_validation_failed" {
		t.Fatalf("%+v", state)
	}
	if raw, _ := os.ReadFile(s.Binary); string(raw) != "original binary" {
		t.Fatal("binary changed")
	}
	for _, call := range env.runner.calls {
		if strings.Contains(call, "restart xray.service") {
			t.Fatal("Xray restarted after failed test")
		}
	}
}
func TestCoreUpgradeSuccessAndRetryDoNotRebuildOrTouchGeodata(t *testing.T) {
	env, s, candidate := coreUpgradeFixture(t)
	if err := env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID); err != nil {
		t.Fatal(err)
	}
	state, _ := env.e.xrayUpgradeState()
	if state.State != "succeeded" {
		t.Fatal(state)
	}
	state.Action = "retry"
	state.ActionID = ID()
	state.State = "launching"
	env.e.saveXrayUpgrade(state)
	env.e.XrayDownload = func(context.Context, string, string) (string, error) {
		t.Fatal("download on restart retry")
		return "", nil
	}
	if err := env.e.RunXrayUpgrade(context.Background(), state.ID, state.ActionID); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(s.Binary); string(raw) != candidate {
		t.Fatal("wrong binary")
	}
	if entries, _ := os.ReadDir(s.Assets); len(entries) != 0 {
		t.Fatal("geodata changed")
	}
}
func TestCoreUpgradeDownloadFailureNeverStopsHelper(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	env.e.XrayDownload = func(context.Context, string, string) (string, error) { return "", errors.New("xray_download_failed") }
	if err := env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID); err == nil {
		t.Fatal("failure ignored")
	}
	if len(env.runner.calls) != 0 {
		t.Fatal(env.runner.calls)
	}
	state, _ := env.e.xrayUpgradeState()
	if state.State != "failed" || state.BackupReady {
		t.Fatal(state)
	}
}
func TestCoreUpgradeHTTPAllowsResponseExtensionButRejectsCommandExtension(t *testing.T) {
	env := newLifecycleEnv(t)
	handler := env.e.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, body := range []string{`{"actionId":"` + ID() + `","binary":"/tmp/evil"}`, `{"actionId":"` + ID() + `","version":"v26.1.1"}`, `{"actionId":"bad"}`} {
		request := httptest.NewRequest("POST", "/v1/xray-upgrade/apply", strings.NewReader(body))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 400 {
			t.Fatalf("%d %s", response.Code, response.Body.String())
		}
	}
	s := &XrayUpgrade{ID: ID(), ActionID: ID(), Version: "v26.10.17", State: "running", UpdatedAt: time.Now()}
	env.e.saveXrayUpgrade(s)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("POST", "/v1/network-probe", nil))
	if response.Code != 409 || !strings.Contains(response.Body.String(), "xray_upgrade_pending") {
		t.Fatal(response.Code, response.Body.String())
	}
}

func TestCoreUpgradeInterruptedWorkerBecomesRecoverable(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	s.State = "running"
	s.Stage = "restart_xray"
	s.BackupReady = true
	s.UpdatedAt = time.Now().Add(-time.Minute)
	if err := writeJSON(filepath.Join(env.e.Store.Root, "xray-upgrade.json"), s); err != nil {
		t.Fatal(err)
	}
	env.runner.output = []byte("inactive\n")
	state, err := env.e.XrayUpgradeStatus(context.Background())
	if err != nil || state.State != "failed" || state.Error != "xray_upgrade_interrupted" || !state.BackupReady {
		t.Fatalf("%+v %v", state, err)
	}
}

func TestCoreUpgradeCancellationTransitions(t *testing.T) {
	for _, tt := range []struct {
		state                    string
		changed, backup, allowed bool
	}{
		{"failed", false, false, true}, {"failed", false, true, true},
		{"failed", true, true, false}, {"running", false, false, false},
		{"launching", false, false, false}, {"succeeded", false, false, false},
		{"rolled_back", true, true, false}, {"cancelled", false, false, false},
	} {
		t.Run(fmt.Sprintf("%s/changed=%t/backup=%t", tt.state, tt.changed, tt.backup), func(t *testing.T) {
			env, s, _ := coreUpgradeFixture(t)
			s.State, s.Changed, s.BackupReady = tt.state, tt.changed, tt.backup
			s.Error = "xray_download_failed"
			env.e.saveXrayUpgrade(s)
			action := ID()
			op, err := env.e.RequestXrayUpgrade(context.Background(), "cancel", Request{OperationID: s.ID, ActionID: action})
			if !tt.allowed {
				if err == nil {
					t.Fatal("illegal cancellation accepted")
				}
				return
			}
			if err != nil || op.State != "cancelled" || op.Error != s.Error {
				t.Fatalf("%+v %v", op, err)
			}
			again, err := env.e.RequestXrayUpgrade(context.Background(), "cancel", Request{OperationID: s.ID, ActionID: action})
			if err != nil || again.State != "cancelled" {
				t.Fatalf("idempotency: %+v %v", again, err)
			}
			if len(env.runner.calls) != 0 {
				t.Fatal("cancel ran host commands", env.runner.calls)
			}
			if raw, _ := os.ReadFile(s.Binary); string(raw) != "original binary" {
				t.Fatal("binary changed")
			}
		})
	}
}

func TestCoreUpgradeCancelDoesNotRequireValidSettings(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	s.State = "failed"
	env.e.saveXrayUpgrade(s)
	os.WriteFile(env.fs.Path(env.e.ConfigPath), []byte("invalid = ["), 0600)
	response := httptest.NewRecorder()
	handler := env.e.Wrap(http.NotFoundHandler())
	handler.ServeHTTP(response, httptest.NewRequest("POST", "/v1/xray-upgrade/cancel", strings.NewReader(`{"operationId":"`+s.ID+`","actionId":"`+ID()+`"}`)))
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if state, _ := env.e.xrayUpgradeState(); state.State != "cancelled" {
		t.Fatal(state)
	}
}

func TestCoreUpgradeRetryFailedRollbackRestoresOldBinary(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	env.runner.failWith = "restart xray.service"
	env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID)
	failed, _ := env.e.xrayUpgradeState()
	failed.Action = "rollback"
	failed.ActionID = ID()
	failed.State = "launching"
	env.e.saveXrayUpgrade(failed)
	if err := env.e.RunXrayUpgrade(context.Background(), failed.ID, failed.ActionID); err == nil {
		t.Fatal("expected restart failure")
	}
	action := ID()
	retry, err := env.e.RequestXrayUpgrade(context.Background(), "retry", Request{OperationID: s.ID, ActionID: action})
	if err != nil || retry.Action != "rollback" {
		t.Fatalf("%+v %v", retry, err)
	}
	if _, err = env.e.RequestXrayUpgrade(context.Background(), "retry", Request{OperationID: s.ID, ActionID: action}); err != nil {
		t.Fatal("retry idempotency", err)
	}
	env.runner.failWith = ""
	if err = env.e.RunXrayUpgrade(context.Background(), retry.ID, retry.ActionID); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(s.Binary); string(raw) != "original binary" {
		t.Fatal("retry installed rejected candidate")
	}
	if state, _ := env.e.xrayUpgradeState(); state.State != "rolled_back" {
		t.Fatal(state)
	}
}

func TestCoreUpgradeValidationDiagnosticIsPublicAndSafe(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	env.e.XrayDownload = func(_ context.Context, _ string, path string) (string, error) {
		os.WriteFile(path, []byte("#!/bin/sh\necho 'failed to build routing config > failed to load GeoIP > list not found: private-list' >&2\nexit 23\n"), 0755)
		return fileHash(path)
	}
	if err := env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID); err == nil {
		t.Fatal("accepted invalid config")
	}
	failed, _ := env.e.xrayUpgradeState()
	raw, _ := json.Marshal(failed.Public())
	if !strings.Contains(string(raw), "failed to load geoip") || strings.Contains(string(raw), "private-list") {
		t.Fatal(string(raw))
	}
	if failed.Error != "xray_config_validation_failed" {
		t.Fatal(failed.Error)
	}
}

func TestCoreUpgradeWorkerWaitsForRequestHandoff(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	release, err := Lock(filepath.Join(env.e.Store.Root, "operation.lock"))
	if err != nil {
		t.Fatal(err)
	}
	// Model systemd starting the worker before the request releases its lock.
	done := make(chan error, 1)
	go func() { done <- env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID) }()
	select {
	case err := <-done:
		release()
		t.Fatalf("worker did not wait for request: %v", err)
	case <-time.After(75 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker never resumed after request released lock")
	}
	if state, _ := env.e.xrayUpgradeState(); state.State != "succeeded" {
		t.Fatal(state)
	}
}

func TestCoreUpgradeApplyAllowedAfterTerminalStates(t *testing.T) {
	for _, state := range []string{"failed", "cancelled", "succeeded", "rolled_back"} {
		t.Run(state, func(t *testing.T) {
			env, s, _ := coreUpgradeFixture(t)
			s.State = state
			env.e.saveXrayUpgrade(s)
			// Stop at installation discovery; never query a network release source.
			discovery := errors.New("fixture discovery boundary")
			env.e.XrayInstallation = func(context.Context) (xrayservice.Installation, error) { return xrayservice.Installation{}, discovery }
			_, err := env.e.RequestXrayUpgrade(context.Background(), "apply", Request{ActionID: ID()})
			if state == "failed" {
				if !errors.Is(err, ErrBusy) {
					t.Fatal(err)
				}
			} else if !errors.Is(err, discovery) {
				t.Fatalf("terminal state blocked a new attempt: %v", err)
			}
		})
	}
}

func TestCoreRetryReusesCandidateAndRevalidatesFixedConfig(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	downloads := 0
	env.e.XrayDownload = func(_ context.Context, _ string, path string) (string, error) {
		downloads++
		script := "#!/bin/sh\nread value < \"$4\"\nif [ \"$value\" = fixed ]; then exit 0; fi\necho 'invalid field' >&2\nexit 23\n"
		if err := os.WriteFile(path, []byte(script), 0755); err != nil {
			return "", err
		}
		return fileHash(path)
	}
	if err := env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID); err == nil {
		t.Fatal("invalid config accepted")
	}
	failed, _ := env.e.xrayUpgradeState()
	if failed.Changed || failed.Diagnostic == "" {
		t.Fatal(failed)
	}
	if !strings.Contains(strings.Join(failed.Events, "\n"), "invalid field") {
		t.Fatal("journal lost Xray diagnostic")
	}
	if err := os.WriteFile(s.Config, []byte("fixed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	next, err := env.e.RequestXrayUpgrade(context.Background(), "retry", Request{OperationID: s.ID, ActionID: ID()})
	if err != nil {
		t.Fatal(err)
	}
	if err = env.e.RunXrayUpgrade(context.Background(), s.ID, next.ActionID); err != nil {
		t.Fatal(err)
	}
	if downloads != 1 {
		t.Fatalf("retry downloaded candidate %d times", downloads)
	}
	done, _ := env.e.xrayUpgradeState()
	if done.State != "succeeded" {
		t.Fatal(done)
	}
}

func TestCoreRestartRetryDoesNotNeedOrReplaceCandidate(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	env.runner.failWith = "restart xray.service"
	if err := env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID); err == nil {
		t.Fatal("restart failure ignored")
	}
	before, err := os.Stat(s.Binary)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(env.e.xrayUpgradeDir(s), "candidate"))
	env.e.XrayDownload = func(context.Context, string, string) (string, error) {
		t.Fatal("restart retry downloaded binary")
		return "", nil
	}
	env.runner.failWith = ""
	next, err := env.e.RequestXrayUpgrade(context.Background(), "retry", Request{OperationID: s.ID, ActionID: ID()})
	if err != nil {
		t.Fatal(err)
	}
	if err = env.e.RunXrayUpgrade(context.Background(), s.ID, next.ActionID); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(s.Binary)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("restart retry replaced installed file", err)
	}
}

func TestCoreRetryRejectsDriftInsteadOfOverwritingAnotherBinary(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	env.runner.failWith = "restart xray.service"
	env.e.RunXrayUpgrade(context.Background(), s.ID, s.ActionID)
	if err := os.WriteFile(s.Binary, []byte("operator binary"), 0755); err != nil {
		t.Fatal(err)
	}
	env.runner.failWith = ""
	next, err := env.e.RequestXrayUpgrade(context.Background(), "retry", Request{OperationID: s.ID, ActionID: ID()})
	if err != nil {
		t.Fatal(err)
	}
	if err = env.e.RunXrayUpgrade(context.Background(), s.ID, next.ActionID); err == nil || err.Error() != "xray_binary_changed" {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(s.Binary)
	if string(raw) != "operator binary" {
		t.Fatal("operator binary overwritten")
	}
	failed, _ := env.e.xrayUpgradeState()
	if !failed.BackupReady || !failed.Changed {
		t.Fatal("rollback evidence lost")
	}
}

func TestCoreInterruptedReplacementRevalidatesBeforeCopy(t *testing.T) {
	env, s, _ := coreUpgradeFixture(t)
	dir := env.e.xrayUpgradeDir(s)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(dir, "candidate")
	if err := os.WriteFile(candidate, []byte("#!/bin/sh\necho 'invalid field' >&2\nexit 23\n"), 0755); err != nil {
		t.Fatal(err)
	}
	s.CandidateHash, _ = fileHash(candidate)
	s.BackupHash, _ = fileHash(s.Binary)
	if err := replaceXrayBinary(s.Binary, filepath.Join(dir, "previous"), s.BackupHash); err != nil {
		t.Fatal(err)
	}
	// The crash happened after persisting Changed but before replacing the file.
	s.Changed = true
	s.BackupReady = true
	s.State = "failed"
	s.Stage = "replace_binary"
	env.e.saveXrayUpgrade(s)
	next, err := env.e.RequestXrayUpgrade(context.Background(), "retry", Request{OperationID: s.ID, ActionID: ID()})
	if err != nil {
		t.Fatal(err)
	}
	if err = env.e.RunXrayUpgrade(context.Background(), s.ID, next.ActionID); err == nil || err.Error() != "xray_config_validation_failed" {
		t.Fatal(err)
	}
	hash, _ := fileHash(s.Binary)
	if hash != s.BackupHash {
		t.Fatal("installed candidate without validation")
	}
	failed, _ := env.e.xrayUpgradeState()
	if failed.Diagnostic == "" {
		t.Fatal("validation reason lost")
	}
}
