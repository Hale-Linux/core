package engine

import (
	"context"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
)

// Undo takes an event back.
func (e *Engine) Undo(ctx context.Context, by Caller, event string, w Wait) (api.Answer, error) {
	rec, ok := e.journal.Get(event)
	if !ok || !e.sees(by, rec) {
		return api.Answer{}, ErrUnknown
	}
	if rec.Back == nil {
		return denied(notUndoable), nil
	}
	req := *rec.Back
	req.Reason = rec.Reason
	from := origin{undoes: rec.ID, own: rec.UID == by.UID, first: rec.Asked, inside: true}
	if rec.Undo != api.UndoYes {
		// Whoever asked for this a moment ago may only want to hear how it went.
		if j := e.unheard(by, req, from); j != nil && !w.Fresh {
			return e.wait(ctx, j, w), nil
		}
		return denied(notUndoable), nil
	}
	return e.submit(ctx, by, req, w, from)
}

// unheard finds the job of a request, if it is there.
func (e *Engine) unheard(by Caller, req api.Request, from origin) *job {
	def, args, err := action.Resolve(req, from.inside)
	if err != nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.jobs[keyOf(by.UID, api.Request{Tool: def.Tool, Action: def.Name, Args: args}, from.undoes)]
}

// Retry asks for something again that failed or was refused.
func (e *Engine) Retry(ctx context.Context, by Caller, event string, w Wait) (api.Answer, error) {
	rec, ok := e.journal.Get(event)
	if !ok || !e.sees(by, rec) || rec.Request == nil {
		return api.Answer{}, ErrUnknown
	}
	if rec.State != api.StateFailed && rec.State != api.StateRefused {
		return denied(notRepeatable), nil
	}
	if rec.Undoes != "" {
		return e.Undo(ctx, by, rec.Undoes, w)
	}
	if action.Large(rec.Request.Tool, rec.Request.Action) {
		return denied(askAnew), nil
	}
	req := *rec.Request
	req.Reason = rec.Reason
	// The mode is the one internal action that is asked for and not undone with.
	return e.submit(ctx, by, req, w, origin{first: rec.Asked, inside: req.Tool == "hale"})
}
