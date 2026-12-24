package engine

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

// job is one request on its way. Fields below the lock line belong to Engine.mu.
type job struct {
	id     string
	key    string
	by     Caller
	asker  api.Asker // who asked at first
	def    *action.Def
	req    api.Request // as it is performed
	undoes string
	own    bool // it takes back something of the same person
	reason string
	done   chan struct{} // closed when settled
	asked  chan struct{} // closed when the person is asked
	stop   context.CancelCauseFunc

	// book is held while the event is changed and written down, so that a later
	// line about it never comes before an earlier one. It is taken before Engine.mu.
	book sync.Mutex

	// guarded by Engine.mu
	rec      journal.Record
	plan     *action.Plan
	ring     int
	waiting  *api.Pending   // while the person is asked
	verdict  policy.Verdict // what the rules say to that, whoever sits there
	deciding bool           // an approval is being checked
	expiry   *time.Timer
	yes      chan bool // buffered; the person's decision
	approved bool
	told     bool // somebody was told that it takes longer
	answer   api.Answer
	at       time.Time // settled
}

// reads reports whether an action only looks. It has no event.
func (e *Engine) reads(j *job) bool { return j.def.TierOf(e.policy, orEmpty(j.plan)) == policy.Read }

func (j *job) settled() bool { return !j.at.IsZero() }

// outcome is how a job ends.
type outcome struct {
	state  string // of the event
	detail text.T
	result action.Result
	output string
	reason string // for the assistant
	silent bool   // nothing was done, and nobody needs to read about it who was not told to
	remote bool   // it failed for a cause outside of this computer
}

// Why a job was stopped from outside.
var (
	errCancelled = errors.New("cancelled")
	errLocked    = errors.New("locked")
	errClosing   = errors.New("closing")
	errExpired   = errors.New("expired")
	errAway      = errors.New("away")
	errSaidNo    = errors.New("no")
)

func detailOf(cause error) text.T {
	switch cause {
	case errLocked:
		return text.New("Memo kilitlenince durduruldu.", "It was stopped when Memo was locked.")
	case errClosing:
		return text.New("Bilgisayar kapanırken durduruldu.", "It was stopped while the computer was shutting down.")
	case errExpired:
		return text.New("Yanıt gelmedi, hiçbir şey değişmedi.", "There was no answer. Nothing was changed.")
	case errAway:
		return text.New("Oturum kapandı, hiçbir şey değişmedi.", "The session ended. Nothing was changed.")
	case errSaidNo:
		return text.New("İzin vermedin, hiçbir şey değişmedi.", "You did not allow it. Nothing was changed.")
	}
	return text.New("Vazgeçildi.", "It was called off.")
}

// Reasons to refuse without asking anybody.
var (
	tooMany       = text.New("Aynı anda çok fazla istek var.", "There are too many requests at the same time.")
	notUndoable   = text.New("Bu iş geri alınamaz ya da zaten geri alındı.", "This cannot be undone, or it was undone already.")
	notRepeatable = text.New("Yalnızca olmayan işler yeniden denenir.", "Only something that did not work can be tried again.")
	askAnew       = text.New("Bunu yeniden denemek için yardımcından tekrar iste.", "To try this again, ask your assistant for it once more.")
	onlyAdmins    = text.New("Bunu yalnızca bilgisayarın yöneticisi yapabilir.", "Only an administrator of this computer can do this.")
	modeLocked    = text.New("Memo kilitli, sisteme dokunamaz.", "Memo is locked and cannot touch the system.")
	saidNoBefore  = text.New("Az önce izin vermedin. Bir dakika sonra yeniden sorulabilir.", "You said no a moment ago. It can be asked again in a minute.")
	tired         = text.New("Üst üste çok fazla izin istendi, bir süre yeni istek sorulmayacak.", "Too many approvals were asked for in a row. No more will be asked for a while.")
)

func denied(why text.T) api.Answer {
	return api.Answer{Status: api.StatusDenied, Reason: why.EN, Text: why}
}

func ringOf(t policy.Tier) int {
	switch t {
	case policy.Session:
		return 1
	case policy.System:
		return 2
	case policy.Critical:
		return 3
	}
	return 0
}

// work carries a job from the request to its end.
func (e *Engine) work(ctx context.Context, j *job) {
	defer j.stop(nil)
	defer func() {
		if r := recover(); r != nil {
			e.log.Error("an action crashed", "action", j.def.Name, "panic", r, "stack", string(debug.Stack()))
			e.settle(j, outcome{state: api.StateFailed, detail: text.New("Beklenmeyen bir hata oldu.", "Something unexpected went wrong."), output: "internal error"})
		}
	}()
	plan, err := e.makePlan(ctx, j, false)
	if err != nil {
		o := e.failed(ctx, err)
		o.silent = true // nothing was tried
		e.settle(j, o)
		return
	}
	if !plan.Nothing.Empty() {
		e.settle(j, outcome{state: api.StateDone, detail: plan.Nothing, output: plan.Nothing.EN, silent: true})
		return
	}
	verdict, why := e.decide(j, plan)
	e.mu.Lock()
	j.plan, j.ring = plan, ringOf(j.def.TierOf(e.policy, plan))
	e.mu.Unlock()
	switch verdict {
	case policy.Refuse:
		e.settle(j, outcome{state: api.StateRefused, detail: why, reason: why.EN, silent: e.known(j.key)})
		return
	case policy.Hold, policy.Password:
		if !e.ask(ctx, j, plan, verdict) {
			return
		}
	case policy.Run:
		if j.by.UID != 0 && j.ring > 0 && !e.within(j.by.UID) {
			e.settle(j, outcome{state: api.StateRefused, detail: tooMany, reason: tooMany.EN, silent: true})
			return
		}
	}
	e.carryOut(ctx, j)
}

// known reports whether a refusal by the rules need not be written down again.
// Whoever keeps asking must not push everything else out of the journal.
func (e *Engine) known(key string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tidy()
	if _, ok := e.barred[key]; ok || len(e.barred) >= maxBarred {
		return true
	}
	e.barred[key] = time.Now()
	return false
}

// within counts a change that is made without asking and reports whether there
// have not been too many of them.
func (e *Engine) within(uid uint32) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tidy()
	if len(e.changes[uid]) >= maxChanges {
		return false
	}
	e.changes[uid] = append(e.changes[uid], time.Now())
	return true
}

func (e *Engine) makePlan(ctx context.Context, j *job, again bool) (*action.Plan, error) {
	limit := e.Times.Plan
	if again {
		limit = e.Times.Recheck
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return j.def.Plan(ctx, e.world, action.Call{UID: j.by.UID, Admin: e.admin(j.by), Args: j.req.Args, Event: j.id, Again: again, Undoes: j.own})
}

func (e *Engine) admin(by Caller) bool { return by.UID == 0 || e.seats.Admin(by.UID) }

// decide applies the rules to a plan.
func (e *Engine) decide(j *job, plan *action.Plan) (policy.Verdict, text.T) {
	if !plan.Refuse.Empty() {
		return policy.Refuse, plan.Refuse
	}
	tier := j.def.TierOf(e.policy, plan)
	if j.def.ForAdmins(plan, tier) && !e.admin(j.by) {
		return policy.Refuse, onlyAdmins
	}
	verdict := policy.Decide(e.policy.Mode(), tier)
	if j.by.UID == 0 {
		return policy.Run, text.T{} // root can do all of this anyway, and nobody is there to ask
	}
	if plan.Less {
		return policy.Run, text.T{}
	}
	if plan.Always {
		return policy.Password, text.T{}
	}
	if verdict == policy.Refuse {
		return verdict, modeLocked
	}
	if (plan.Hold || j.def.Asks) && verdict == policy.Run {
		return policy.Hold, text.T{}
	}
	return verdict, text.T{}
}

// carryOut does what was planned, one job at a time in each lane.
func (e *Engine) carryOut(ctx context.Context, j *job) {
	read := e.reads(j)
	if !read {
		e.write(j, func(r *journal.Record) bool {
			r.State, r.Title, r.Detail = api.StateRunning, j.plan.Titles.Doing, text.T{}
			return true
		})
	}
	leave, ok := e.enter(ctx, j)
	if !ok {
		e.settle(j, e.failed(ctx, ctx.Err()))
		return
	}
	defer leave()
	limit := j.def.Limit
	if limit == 0 {
		limit = time.Minute
	}
	doing, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	result, err := j.plan.Do(doing, func(n action.News) {
		if !read {
			e.note(j, n)
		}
	})
	if err != nil {
		o := e.failed(doing, err)
		o.silent = read
		if p := (*action.Problem)(nil); errors.As(err, &p) && p.Again && j.by.UID != 0 {
			e.pending.Add(1) // so that nobody thinks it is all over in between
			defer e.pending.Done()
			defer e.start(j.by, j.def, j.req, j.reason, true, origin{undoes: j.undoes, own: j.own, first: &j.asker})
		}
		e.settle(j, o)
		return
	}
	e.settle(j, outcome{state: api.StateDone, detail: result.Detail, output: result.Output, result: result, silent: read})
}

// write changes the event of a job and writes it down, unless the job has ended or
// change says no. It reports whether it did.
func (e *Engine) write(j *job, change func(*journal.Record) bool) bool {
	j.book.Lock()
	defer j.book.Unlock()
	rec, ok := e.alter(j, change)
	if ok {
		e.record(rec)
	}
	return ok
}

// alter changes the event of a job that has not ended. The caller holds its book.
func (e *Engine) alter(j *job, change func(*journal.Record) bool) (journal.Record, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ok := !j.settled() && change(&j.rec)
	return j.rec, ok
}

// begun gives a job an event while its plan is still being made, because somebody
// is about to be told to follow it.
func (e *Engine) begun(j *job) {
	e.write(j, func(r *journal.Record) bool {
		if e.reads(j) || r.State != "" {
			return false
		}
		r.State, r.Title = api.StateRunning, j.def.TitlesBefore().Doing
		return true
	})
}

// note tells how a job goes on, without writing it down.
func (e *Engine) note(j *job, n action.News) {
	j.book.Lock()
	defer j.book.Unlock()
	if rec, ok := e.alter(j, func(r *journal.Record) bool {
		r.Detail, r.Progress = n.Detail, n.Progress
		return true
	}); ok {
		e.journal.Note(rec)
		e.changed()
	}
}

// enter waits for the turn of a job in its lane.
func (e *Engine) enter(ctx context.Context, j *job) (leave func(), ok bool) {
	if j.def.Lane == "" {
		return func() {}, true
	}
	e.mu.Lock()
	lane := e.lanes[j.def.Lane]
	if lane == nil {
		lane = make(chan struct{}, 1)
		e.lanes[j.def.Lane] = lane
	}
	e.mu.Unlock()
	select {
	case lane <- struct{}{}:
		return func() { <-lane }, true
	case <-ctx.Done():
		return nil, false
	}
}

// failed describes an error to the person and to the assistant.
func (e *Engine) failed(ctx context.Context, err error) outcome {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.DeadlineExceeded) && !errors.Is(cause, context.Canceled) {
			why := detailOf(cause)
			return outcome{state: api.StateFailed, detail: why, reason: why.EN}
		}
		why := text.New("Çok uzun sürdü, durduruldu.", "It took too long and was stopped.")
		return outcome{state: api.StateFailed, detail: why, reason: why.EN}
	}
	var p *action.Problem
	if errors.As(err, &p) {
		return outcome{state: api.StateFailed, detail: p.Text, output: p.Output, reason: p.Text.EN, remote: p.Remote}
	}
	e.log.Error("an action failed", "error", err)
	why := text.New("Beklenmeyen bir hata oldu.", "Something unexpected went wrong.")
	return outcome{state: api.StateFailed, detail: why, output: err.Error(), reason: why.EN}
}

// settle ends a job, once.
func (e *Engine) settle(j *job, o outcome) { e.end(j, o, false) }

// withdraw ends a job only if the person is still being asked. It reports false
// when an approval came first: then the job is on its way.
func (e *Engine) withdraw(j *job, cause error) bool {
	return e.end(j, outcome{state: api.StateRefused, detail: detailOf(cause)}, true)
}

// end closes a job and lets everybody who waits know.
func (e *Engine) end(j *job, o outcome, onlyWaiting bool) bool {
	ended, wasWaiting := e.close(j, o, onlyWaiting)
	if !ended {
		return false
	}
	close(j.done)
	j.stop(nil)
	if wasWaiting {
		e.Announce()
	}
	e.pending.Done()
	return true
}

// close settles a job, writes its event down and marks the one that was undone.
func (e *Engine) close(j *job, o outcome, onlyWaiting bool) (ended, wasWaiting bool) {
	j.book.Lock()
	defer j.book.Unlock()
	e.mu.Lock()
	if j.settled() || onlyWaiting && j.waiting == nil {
		e.mu.Unlock()
		return false, false
	}
	j.at = time.Now()
	wasWaiting = j.waiting != nil
	j.waiting = nil
	if j.expiry != nil {
		j.expiry.Stop()
	}
	status := map[string]string{api.StateDone: api.StatusOK, api.StateFailed: api.StatusFailed, api.StateRefused: api.StatusDenied}[o.state]
	j.answer = api.Answer{Status: status, Ring: j.ring, Output: clip(o.output, outputOf(j.def)), Reason: o.reason, Text: o.detail, Remote: o.remote}
	if status == api.StatusDenied && o.reason == "" {
		j.answer.Reason = o.detail.EN
	}
	rec := j.rec
	rec.Progress = nil
	// An event that was begun has to end, also when nothing came of it.
	write := rec.State != "" || j.plan != nil && !o.silent
	if write {
		rec.State, rec.Detail, rec.Remote = o.state, o.detail, o.remote
		titles := j.def.TitlesBefore()
		if j.plan != nil {
			titles = j.plan.Titles
		}
		switch o.state {
		case api.StateDone:
			rec.Title = titles.Done
			if !o.result.Title.Done.Empty() {
				rec.Title = o.result.Title.Done
			}
			if j.approved {
				rec.Detail = joined(text.New("Onayınla yapıldı.", "Done with your approval."), o.detail)
			}
			if rec.Back = o.result.Back; rec.Back != nil && j.undoes == "" {
				rec.Undo = api.UndoYes
			}
		case api.StateFailed:
			rec.Title = titles.Failed
		case api.StateRefused:
			rec.Title = titles.Refused
		}
		j.answer.SnapshotID, j.answer.UndoAvailable = j.id, rec.Undo == api.UndoYes
	}
	j.rec = rec
	if e.reads(j) && !j.told && e.jobs[j.key] == j {
		delete(e.jobs, j.key) // nobody comes back for it
	}
	e.mu.Unlock()
	if o.state == api.StateFailed && o.output != "" && j.by.UID == 0 {
		// Nobody was there to read what the program said.
		e.log.Warn("the system could not do something by itself", "action", j.def.Name, "said", o.output)
	}

	// First on the disk, then to whoever waits.
	if write {
		e.record(rec)
	}
	// Somebody else may have taken it back already: then it is undone all the same.
	if o.state == api.StateDone && j.undoes != "" {
		if old, ok := e.journal.Get(j.undoes); ok {
			old.State, old.Undo = api.StateUndone, api.UndoDone
			e.record(old)
		}
	}
	return true, wasWaiting
}

func orEmpty(p *action.Plan) *action.Plan {
	if p == nil {
		return &action.Plan{}
	}
	return p
}

func joined(a, b text.T) text.T {
	if b.Empty() {
		return a
	}
	return text.New(a.TR+" "+b.TR, a.EN+" "+b.EN)
}

// outputOf is how much an action may say.
func outputOf(d *action.Def) int {
	if d.Long {
		return maxLong
	}
	return maxOutput
}

// clip keeps the end of a long output, which is where results and errors are.
func clip(s string, most int) string {
	s = strings.ToValidUTF8(s, "\ufffd")
	if len(s) <= most {
		return s
	}
	cut := len(s) - most
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return fmt.Sprintf("[%d bytes left out]\n%s", cut, s[cut:])
}
