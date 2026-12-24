package engine

import (
	"context"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
)

// SetMode changes how much may be done without asking.
func (e *Engine) SetMode(ctx context.Context, by Caller, mode string, w Wait) (api.Answer, error) {
	return e.submit(ctx, by, api.Request{Tool: "hale", Action: "mode", Args: map[string]string{"mode": mode}}, w, origin{inside: true})
}

// Rules is what the policy comes to for somebody.
func (e *Engine) Rules(by Caller) api.Rules { return action.Rules(e.policy, e.admin(by)) }

// Mode returns the mode in force.
func (e *Engine) Mode() policy.Mode { return e.policy.Mode() }

// applyMode is called by the action that changes the mode.
func (e *Engine) applyMode(m policy.Mode) error {
	err := e.policy.SetMode(m)
	e.saveLater()
	e.out.ModeChanged(e.policy.Mode())
	if m == policy.Locked {
		e.stopAll(errLocked)
	}
	return err
}

// saveLater goes on trying to write the mode down as long as the file says something
// else: when haled leaves before that, the mode in force is forgotten.
func (e *Engine) saveLater() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.saving != nil {
		e.saving.Stop()
		e.saving = nil
	}
	if !e.policy.Unsaved() {
		return
	}
	e.saving = time.AfterFunc(e.Times.Save, func() {
		if e.policy.Save() == nil {
			e.log.Info("the mode is saved now")
		}
		e.saveLater()
	})
}
