package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoveryDecisionsForExistingJournals(t *testing.T) {
	for _, tc := range []struct {
		name, state, stage, last, retry                 string
		snapshot, prerequisite, cancel, verify, blocked bool
	}{
		{"prepared", "prepared", "prepared", "", "retry", false, false, true, false, false},
		{"download failed", "failed", "download", "", "retry", false, false, true, false, true},
		{"prerequisite may have changed", "failed", "download", "", "retry", false, true, false, false, true},
		{"partially installed", "interrupted", "replace:binary", "apply", "retry", true, false, false, false, true},
		{"installed awaiting check", "failed", "verify", "apply", "verify", true, false, false, true, true},
		{"interrupted verification launch", "interrupted", "launching", "verify", "verify", true, false, false, true, true},
		{"rollback failed", "failed", "rollback:binary", "rollback", "rollback", true, false, false, false, true},
		{"rollback awaiting check", "failed", "verify", "rollback", "verify", true, false, false, true, true},
		{"cancelled", "cancelled", "complete", "cancel", "retry", false, false, false, false, false},
		{"success", "succeeded", "complete", "apply", "retry", true, false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := &Operation{State: tc.state, Stage: tc.stage, SnapshotReady: tc.snapshot, XrayInstallStarted: tc.prerequisite}
			if tc.last != "" {
				op.Attempts = []Attempt{{Action: tc.last}}
			}
			if op.CanCancel() != tc.cancel || op.CanVerify() != tc.verify || op.RetryAction() != tc.retry || op.blocksMutations() != tc.blocked {
				t.Fatalf("unexpected decisions: %+v", op.Public())
			}
		})
	}
}

func TestVerifyRetryDoesNotNeedCandidateOrSavedInstaller(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		t.Run(map[bool]string{false: "install", true: "rollback"}[rollback], func(t *testing.T) {
			env := newLifecycleEnv(t)
			seedLifecycleInstalled(t, env)
			op := makeLifecycleOperation(t, env, "failed", false, true)
			op.Stage = "verify"
			op.SnapshotReady = true
			previousAction := "apply"
			if rollback {
				previousAction = "rollback"
			}
			op.Attempts = []Attempt{{ID: ID(), Action: previousAction, State: "failed", Stage: "verify", Error: "new_version_unavailable"}}
			if err := env.e.Store.Save(op); err != nil {
				t.Fatal(err)
			}
			// Recovery checks the installed release, without a candidate or installer.
			os.RemoveAll(filepath.Join(env.e.Store.Dir(op.ID), "bundle"))
			os.Remove(filepath.Join(env.e.Store.Root, "installer"))
			before := readLifecycleFile(t, env.fs.Path("/usr/local/bin/xray-core-helper"))
			checks := 0
			env.e.Check = func(_ context.Context, current *Operation) error {
				checks++
				if current.rollingBack() != rollback {
					t.Fatal("verification lost rollback direction")
				}
				if checks == 1 {
					return errors.New("new_version_unavailable")
				}
				return nil
			}
			for attempt := 0; attempt < 2; attempt++ {
				actionID := ID()
				requested, err := env.e.Request(context.Background(), op.ID, "retry", actionID)
				if err != nil {
					t.Fatal(err)
				}
				if requested.Attempts[len(requested.Attempts)-1].Action != "verify" {
					t.Fatal("retry reinstalls instead of verifying")
				}
				launch := env.runner.calls[len(env.runner.calls)-1]
				if !strings.Contains(launch, env.e.InstallerSource+" -config ") {
					t.Fatalf("old installer selected: %s", launch)
				}
				runErr := env.e.Run(context.Background(), op.ID, actionID)
				if (runErr != nil) != (attempt == 0) {
					t.Fatalf("attempt %d: %v", attempt, runErr)
				}
			}
			done, _ := env.e.Store.Load()
			want := "succeeded"
			if rollback {
				want = "rolled_back"
			}
			if done.State != want || len(done.Attempts) != 3 {
				t.Fatalf("%+v", done)
			}
			if readLifecycleFile(t, env.fs.Path("/usr/local/bin/xray-core-helper")) != before {
				t.Fatal("verification replaced files")
			}
			for _, call := range env.runner.calls {
				if !strings.Contains(call, "systemd-run") && !strings.Contains(call, "systemctl restart xray-core-helper.service") && !strings.Contains(call, "systemctl start xrayui-web.service") {
					t.Fatalf("verification mutated installation: %s", call)
				}
			}
		})
	}
}

func TestCancelPreservesEvidenceAndRejectsStaleOrChangedOperation(t *testing.T) {
	env := newLifecycleEnv(t)
	op := makeLifecycleOperation(t, env, "failed", false, false)
	op.Error = "release_checksum_mismatch"
	op.Stage = "download"
	if err := env.e.Store.Save(op); err != nil {
		t.Fatal(err)
	}
	actionID := ID()
	cancelled, err := env.e.Request(context.Background(), op.ID, "cancel", actionID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.State != "cancelled" || cancelled.Error != "release_checksum_mismatch" {
		t.Fatal(cancelled)
	}
	if len(env.runner.calls) != 0 {
		t.Fatal("cancel touched services")
	}
	if _, err = env.e.Request(context.Background(), op.ID, "cancel", actionID); err != nil {
		t.Fatal(err)
	}
	if _, err = env.e.Request(context.Background(), op.ID, "apply", ID()); !errors.Is(err, ErrBusy) {
		t.Fatal("cancelled operation reopened", err)
	}
	next := makeLifecycleOperation(t, env, "failed", false, false)
	next.SnapshotReady = true
	env.e.Store.Save(next)
	if _, err = env.e.Request(context.Background(), next.ID, "cancel", ID()); !errors.Is(err, ErrBusy) {
		t.Fatal("changed installation cancelled", err)
	}
	if _, err = env.e.Request(context.Background(), op.ID, "retry", ID()); !errors.Is(err, ErrBusy) {
		t.Fatal("historical operation reactivated", err)
	}
	raw, _ := os.ReadFile(filepath.Join(env.e.Store.Dir(op.ID), "state.json"))
	var preserved Operation
	if json.Unmarshal(raw, &preserved) != nil || preserved.State != "cancelled" {
		t.Fatal("history lost")
	}
}

func TestHelperRetryContinuesFailedRollback(t *testing.T) {
	env := newLifecycleEnv(t)
	op := makeLifecycleOperation(t, env, "failed", false, false)
	op.SnapshotReady = true
	op.Stage = "rollback:binary"
	op.Attempts = []Attempt{{ID: ID(), Action: "rollback", State: "failed"}}
	env.e.Store.Save(op)
	next, err := env.e.Request(context.Background(), op.ID, "retry", ID())
	if err != nil {
		t.Fatal(err)
	}
	if next.Attempts[len(next.Attempts)-1].Action != "rollback" {
		t.Fatal("retry changed rollback into installation")
	}
}

func TestPreparationRetryCannotReopenCancelledOrSupersededOperation(t *testing.T) {
	env := newLifecycleEnv(t)
	old := makeLifecycleOperation(t, env, "cancelled", false, false)
	old.CandidateDigest = ""
	old.SnapshotReady = false
	env.e.Store.Save(old)
	if _, err := env.e.prepare(context.Background(), old.TargetVersion, &old.Web, "", old.ID); !errors.Is(err, ErrBusy) {
		t.Fatal("cancelled operation reopened", err)
	}
	next := makeLifecycleOperation(t, env, "failed", false, false)
	next.CandidateDigest = ""
	next.SnapshotReady = false
	env.e.Store.Save(next)
	if _, err := env.e.prepare(context.Background(), old.TargetVersion, &old.Web, "", old.ID); !errors.Is(err, ErrBusy) {
		t.Fatal("stale retry replaced current operation", err)
	}
	current, _ := env.e.Store.Load()
	if current.ID != next.ID || current.State != "failed" {
		t.Fatal("retry changed current operation", current)
	}
}
