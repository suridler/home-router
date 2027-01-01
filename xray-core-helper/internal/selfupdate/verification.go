package selfupdate

import "context"

// runVerification never installs, downloads, snapshots or restores files. The
// service restart lets a daemon in maintenance mode construct the real API.
func (e *Engine) runVerification(ctx context.Context, op *Operation) (result error) {
	op.State = "verifying"
	op.Attempts[len(op.Attempts)-1].State = "verifying"
	op.Set("verify")
	if err := e.Store.Save(op); err != nil {
		return err
	}
	defer func() {
		if result != nil {
			op.Fail(errorCode(result))
			_ = e.Store.Save(op)
		}
	}()
	if err := e.unit(ctx, "restart", "xray-core-helper.service"); err != nil {
		return err
	}
	if op.Web {
		if err := e.unit(ctx, "start", "xrayui-web.service"); err != nil {
			return err
		}
	}
	if e.Check != nil {
		result = e.Check(ctx, op)
	} else {
		result = e.verify(ctx, op)
	}
	if result != nil {
		return result
	}
	state := "succeeded"
	if op.rollingBack() {
		state = "rolled_back"
	}
	op.Finish(state)
	return e.Store.Save(op)
}
