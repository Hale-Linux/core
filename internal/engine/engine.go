// Package engine decides about requests: what runs at once, what the person is
// asked about, what is refused. It carries out what was agreed to, writes down
// what happened and takes it back when asked to.
package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

// Caller is who asks, as the kernel tells it and not as the caller says.
type Caller struct {
	UID   uint32
	Actor string // one of the Actor values of the api package
	Asker api.Asker
	// Direct is set when the person asked for it with their own hands, on the
	// desktop or in a terminal, and expects to be asked back.
	Direct bool
	// Around is set for a command below the assistant that asks past its tools.
	Around bool
}

// assistants are those that Memo can run, by their id.
var assistants = map[string]string{"claude-code": "Claude", "codex": "Codex", "opencode": "OpenCode"}

// For returns the caller with the name of the assistant that it asks for. Only Memo
// is believed; an assistant that is not known counts as Memo.
func (c Caller) For(assistant string) Caller {
	if c.Actor == api.ActorMemo && c.Asker.Known && c.Asker.Who == "Memo" {
		c.Asker.Assistant = assistants[assistant]
	}
	return c
}

// Seats knows who sits at the computer.
type Seats interface {
	// Present reports whether a person has an active session on this computer.
	Present(ctx context.Context, uid uint32) (bool, error)
	// Standing says how a person stands who is asked something.
	Standing(ctx context.Context, uid uint32) (action.Standing, error)
	// Reveal is called when somebody at the keyboard has proved to be a person, and
	// Cover when an approval screen has closed.
	Reveal(uid uint32)
	Cover()
	// Admin reports whether a person administers the computer.
	Admin(uid uint32) bool
}

// Listener hears about changes. Its methods return quickly.
type Listener interface {
	EventsChanged()
	PendingChanged(Questions)
	ModeChanged(policy.Mode)
	// Show asks for the approval screen.
	Show()
}

// Errors for callers who did something wrong.
var (
	ErrUnknown = errors.New("nothing with this id")
	ErrAway    = errors.New("only somebody who sits at this computer can ask")
)

// Times are the waiting times. Tests make them short.
type Times struct {
	Hold    time.Duration // how long an answer may take before "not yet" is one
	Expire  time.Duration // how long a question stays open
	Keep    time.Duration // how long a result waits for somebody who asks again
	Look    time.Duration // the same for what was only read, which grows old
	Cool    time.Duration // how long a refused request is not asked again
	Plan    time.Duration // how long working something out may take
	Tired   time.Duration // the time in which too many refusals count
	Recheck time.Duration // how long the second look before the deed may take
	Save    time.Duration // how long until the mode is written again when that failed
}

const (
	tiredAfter = 5   // refusals after which nothing more is asked for a while
	maxChanges = 100 // changes without asking in the same time
	maxBarred  = 20  // refusals by the rules that are written down in the same time
	maxJobs    = 16  // of one person at once
	maxOutput  = 60 << 10
)

// Engine is safe for use by several goroutines.
type Engine struct {
	world   *action.World
	journal *journal.Journal
	policy  *policy.Policy
	seats   Seats
	out     Listener
	log     *slog.Logger
	Times   Times

	mu      sync.Mutex
	jobs    map[string]*job        // by key; settled ones only until somebody has heard the result
	refused map[string]time.Time   // by the person, by key
	noes    map[uint32][]time.Time // refusals of a person
	changes map[uint32][]time.Time // changes that were made without asking
	barred  map[string]time.Time   // refused by the rules and written down, by key
	lanes   map[string]chan struct{}
	shown   time.Time
	saving  *time.Timer    // for a mode that could not be written down
	pending sync.WaitGroup // jobs that are not settled

	tell    sync.Mutex // guards the one below
	telling bool
	asking  sync.Mutex // held while the list of questions is made and handed out
}

// New prepares an engine. The journal must be settled already.
func New(w *action.World, j *journal.Journal, s Seats, out Listener, log *slog.Logger) *Engine {
	a := w.Policy.Approval
	e := &Engine{world: w, journal: j, policy: w.Policy, seats: s, out: out, log: log,
		Times: Times{Hold: time.Duration(a.HoldSeconds) * time.Second, Expire: time.Duration(a.ExpiresSeconds) * time.Second, Keep: 10 * time.Minute,
			Look: 30 * time.Second, Cool: time.Minute, Plan: 90 * time.Second, Tired: 10 * time.Minute, Recheck: 20 * time.Second, Save: 10 * time.Second},
		jobs: map[string]*job{}, refused: map[string]time.Time{}, noes: map[uint32][]time.Time{},
		changes: map[uint32][]time.Time{}, barred: map[string]time.Time{}, lanes: map[string]chan struct{}{}}
	w.SetMode = e.applyMode
	return e
}

// Present checks that a caller may ask at all.
func (e *Engine) Present(ctx context.Context, uid uint32) error {
	if uid == 0 {
		return nil
	}
	if ok, err := e.seats.Present(ctx, uid); err != nil || !ok {
		return errors.Join(ErrAway, err)
	}
	return nil
}

// Wait says how a caller waits for the result of a request.
type Wait struct {
	Hold time.Duration // how long an answer may take before "not yet" is one
	// Fresh wants the thing done once more. Otherwise a caller who asks again in
	// the same words is told the result of the last time, if nobody has heard it.
	// What only reads has no event to follow, so there this makes no difference.
	Fresh bool
	// Asked is for a caller who wants to know at once that the person is asked.
	Asked bool
}

// Submit performs a request and waits for the result as long as w says. A request
// that is already on its way is not started again: the caller waits for the same
// one. The error is only for requests that make no sense.
func (e *Engine) Submit(ctx context.Context, by Caller, req api.Request, w Wait) (api.Answer, error) {
	return e.submit(ctx, by, req, w, origin{})
}

// origin says where a request comes from when it does not come from outside.
type origin struct {
	undoes string     // the event it takes back
	own    bool       // that event is one of the same person
	first  *api.Asker // who asked at first, if that was before
	inside bool       // the engine made it up itself: internal actions are fine
}

// submit starts or joins a job.
func (e *Engine) submit(ctx context.Context, by Caller, req api.Request, w Wait, from origin) (api.Answer, error) {
	def, args, err := action.Resolve(req, from.inside)
	if err != nil {
		return api.Answer{}, err
	}
	reason := text.Clean(req.Reason, 280)
	req = api.Request{Tool: def.Tool, Action: def.Name, Args: args}
	j, refused := e.start(by, def, req, reason, w.Fresh, from)
	if j == nil {
		return refused, nil
	}
	if by.Direct && e.isWaiting(j) {
		e.show(false)
	}
	return e.wait(ctx, j, w), nil
}

// keyOf is the same for the same request of the same person.
func keyOf(uid uint32, req api.Request, undoes string) string {
	raw, _ := json.Marshal(struct {
		UID    uint32
		Req    api.Request
		Undoes string
	}{uid, req, undoes})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// start finds the job for a request or begins a new one.
func (e *Engine) start(by Caller, def *action.Def, req api.Request, reason string, fresh bool, from origin) (*job, api.Answer) {
	key := keyOf(by.UID, req, from.undoes)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tidy()
	if j := e.jobs[key]; j != nil && !(fresh && j.settled() && !e.reads(j)) {
		return j, api.Answer{}
	}
	mine := 0
	for _, j := range e.jobs {
		if j.by.UID == by.UID && !j.settled() {
			mine++
		}
	}
	if mine >= maxJobs {
		return nil, denied(tooMany)
	}
	j := &job{id: id.New(), key: key, by: by, asker: by.Asker, def: def, req: req, undoes: from.undoes, own: from.own, reason: reason,
		done: make(chan struct{}), asked: make(chan struct{})}
	if from.first != nil {
		j.asker = *from.first
	}
	j.asker.Who, j.asker.Path = text.Clean(j.asker.Who, 40), text.Code(j.asker.Path, 4096)
	j.rec = journal.Record{Request: &req, Undoes: from.undoes, Event: api.Event{ID: j.id, Time: e.world.Now().UnixMilli(), Actor: by.Actor, UID: by.UID,
		Tool: def.Tool, Action: def.Name, Undo: api.UndoNo, Reason: reason, Asked: &j.asker}}
	var ctx context.Context
	ctx, j.stop = context.WithCancelCause(context.Background())
	e.jobs[key] = j
	e.pending.Add(1)
	go e.work(ctx, j)
	return j, api.Answer{}
}

// tidy forgets results nobody came back for. The caller holds the lock.
func (e *Engine) tidy() {
	now := time.Now()
	for key, j := range e.jobs {
		keep := e.Times.Keep
		if e.reads(j) {
			keep = e.Times.Look
		}
		if j.settled() && now.Sub(j.at) > keep {
			delete(e.jobs, key)
		}
	}
	for key, at := range e.refused {
		if now.Sub(at) > e.Times.Cool {
			delete(e.refused, key)
		}
	}
	for key, at := range e.barred {
		if now.Sub(at) > e.Times.Tired {
			delete(e.barred, key)
		}
	}
	for _, times := range []map[uint32][]time.Time{e.noes, e.changes} {
		for uid, list := range times {
			if list = slices.DeleteFunc(list, func(at time.Time) bool { return now.Sub(at) > e.Times.Tired }); len(list) == 0 {
				delete(times, uid)
			} else {
				times[uid] = list
			}
		}
	}
}

func (e *Engine) isWaiting(j *job) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return j.waiting != nil
}

func (e *Engine) isSettled(j *job) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return j.settled()
}

// wait returns the answer of a job, or how it stands when it is time to say so.
func (e *Engine) wait(ctx context.Context, j *job, w Wait) api.Answer {
	timer := time.NewTimer(w.Hold)
	defer timer.Stop()
	asked := j.asked
	e.mu.Lock()
	if !w.Asked || j.approved { // approved: now the result is what counts
		asked = nil
	}
	e.mu.Unlock()
	select {
	case <-j.done:
	case <-asked:
	case <-timer.C:
		e.begun(j)
	case <-ctx.Done():
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !j.settled() {
		j.told = true
		a := api.Answer{Status: api.StatusRunning, Ring: j.ring, SnapshotID: j.id}
		if j.waiting != nil {
			a.Status, a.Reason = api.StatusPending, "The person has not decided yet. Nothing was done."
		}
		return a
	}
	// Whoever is gone has not heard the result: it stays for the next one who asks.
	if ctx.Err() == nil && e.jobs[j.key] == j {
		delete(e.jobs, j.key)
	}
	return j.answer
}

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
	req := *rec.Request
	req.Reason = rec.Reason
	// The mode is the one internal action that is asked for and not undone with.
	return e.submit(ctx, by, req, w, origin{first: rec.Asked, inside: req.Tool == "hale"})
}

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

// Lockdown is the emergency brake: the strictest mode at once, whatever runs is
// stopped, whatever waits is refused.
func (e *Engine) Lockdown(ctx context.Context, by Caller) error {
	// Not only through the action: a full disk or a full queue must not matter.
	detail := text.New("Süren işler durduruldu.", "What was running was stopped.")
	if err := e.policy.SetMode(policy.Locked); err != nil {
		e.log.Error("the mode is locked but could not be saved", "error", err)
		detail = action.Unsaved
	}
	e.saveLater()
	e.stopAll(errLocked)
	e.out.ModeChanged(policy.Locked)
	rec := journal.Record{Event: api.Event{ID: id.New(), Time: e.world.Now().UnixMilli(), Actor: api.ActorUser, UID: by.UID, Tool: "hale", Action: "mode",
		Title: text.New("Memo kilitlendi", "Memo is locked"), Detail: detail,
		State: api.StateDone, Undo: api.UndoNo, Asked: &by.Asker}}
	e.record(rec)
	return ctx.Err()
}

// stopAll stops everything that changes the computer or waits to do so.
func (e *Engine) stopAll(cause error) {
	e.mu.Lock()
	var open []*job
	for _, j := range e.jobs {
		if !j.settled() && (j.def.Tool != "hale" || j.waiting != nil) {
			open = append(open, j)
		}
	}
	e.mu.Unlock()
	for _, j := range open {
		e.halt(j, cause)
	}
}

// halt withdraws the question of a job, or stops it when there is none.
func (e *Engine) halt(j *job, cause error) {
	if !e.withdraw(j, cause) {
		j.stop(cause)
	}
}

// Cancel withdraws a question or stops what is running.
func (e *Engine) Cancel(by Caller, id string) error {
	e.mu.Lock()
	j := e.find(id)
	e.mu.Unlock()
	if j == nil || (j.by.UID != by.UID && by.UID != 0) {
		return ErrUnknown
	}
	e.halt(j, errCancelled)
	return nil
}

// find returns the unsettled job with an id. The caller holds the lock.
func (e *Engine) find(id string) *job {
	for _, j := range e.jobs {
		if j.id == id && !j.settled() {
			return j
		}
	}
	return nil
}

// sees reports whether a person may know about an event: their own ones and what
// the computer did by itself.
func (e *Engine) sees(by Caller, r journal.Record) bool {
	return by.UID == 0 || r.UID == by.UID || r.UID == 0
}

// Events lists what happened, newest first.
func (e *Engine) Events(by Caller, limit int, before int64) []api.Event {
	records := e.journal.List(min(limit, 500), before, func(r journal.Record) bool { return e.sees(by, r) })
	events := make([]api.Event, len(records))
	for i, r := range records {
		events[i] = r.Event
	}
	return events
}

// Pending lists what waits for the person, newest first.
func (e *Engine) Pending(by Caller) []api.Pending {
	return slices.DeleteFunc(e.allPending(), func(p api.Pending) bool { return by.UID != 0 && p.UID != by.UID })
}

func (e *Engine) allPending() []api.Pending {
	e.mu.Lock()
	defer e.mu.Unlock()
	items := []api.Pending{}
	for _, j := range e.jobs {
		if j.waiting != nil {
			items = append(items, *j.waiting)
		}
	}
	slices.SortFunc(items, func(a, b api.Pending) int {
		return cmp.Or(cmp.Compare(b.Created, a.Created), cmp.Compare(b.ID, a.ID)) // two can come in the same moment
	})
	return items
}

// Busy reports whether the service is still needed: something runs, waits, or has
// a result that somebody may come back for, or the mode is not saved.
func (e *Engine) Busy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tidy()
	return len(e.jobs) > 0 || e.policy.Unsaved()
}

// Close stops everything and waits until it is written down.
func (e *Engine) Close() {
	e.stopAll(errClosing)
	e.pending.Wait()
	e.mu.Lock()
	if e.saving != nil {
		e.saving.Stop()
	}
	e.mu.Unlock()
	if err := e.policy.Save(); err != nil {
		e.log.Error("the mode is forgotten now, it could not be saved", "mode", e.policy.Mode(), "error", err)
	}
}

// record writes an event down and tells the desktop.
func (e *Engine) record(rec journal.Record) {
	if err := e.journal.Put(rec); err != nil {
		e.log.Error("cannot write the journal", "event", rec.ID, "error", err)
	}
	e.changed()
}

// changed announces new events, at most ten times a second.
func (e *Engine) changed() {
	e.tell.Lock()
	defer e.tell.Unlock()
	if e.telling {
		return
	}
	e.telling = true
	time.AfterFunc(100*time.Millisecond, func() {
		e.tell.Lock()
		e.telling = false
		e.tell.Unlock()
		e.out.EventsChanged()
	})
}
