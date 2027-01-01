package selfupdate

// Recovery decisions belong to the journal owner, not to the CLI or browser.
// Existing journals need no migration; the durable snapshot and last attempt
// tell us whether files may have changed and which action is safe to resume.
func (op *Operation) recoverable() bool {
	return op != nil && (op.State == "failed" || op.State == "interrupted")
}

// CanCancel closes only an attempt that could not have changed installed files.
func (op *Operation) CanCancel() bool {
	return op != nil && (op.State == "prepared" || op.recoverable()) && !op.SnapshotReady && !op.XrayInstallStarted
}

// CanVerify identifies failures after installation/restoration reached health checks.
func (op *Operation) CanVerify() bool {
	return op.recoverable() && op.SnapshotReady && (op.Stage == "verify" || (len(op.Attempts) > 0 && op.Attempts[len(op.Attempts)-1].Action == "verify"))
}

func (op *Operation) rollingBack() bool {
	for i := len(op.Attempts) - 1; i >= 0; i-- {
		if op.Attempts[i].Action == "verify" {
			continue
		}
		return op.Attempts[i].Action == "rollback"
	}
	return false
}

// RetryAction resumes verification or rollback instead of reinstalling the candidate.
func (op *Operation) RetryAction() string {
	if op.CanVerify() {
		return "verify"
	}
	if op.rollingBack() {
		return "rollback"
	}
	return "retry"
}

func (op *Operation) blocksMutations() bool {
	return op != nil && !terminal(op.State) && op.State != "prepared"
}
