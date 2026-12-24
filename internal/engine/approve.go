package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/journal"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

// ask puts a job in front of the person and waits. It returns true when the job
// may go on; otherwise it is settled already.
func (e *Engine) ask(ctx context.Context, j *job, plan *action.Plan, verdict policy.Verdict) bool {
	if why := e.enough(j); !why.Empty() {
		e.settle(j, outcome{state: api.StateRefused, detail: why, reason: why.EN, silent: true})
		return false
	}
	if e.seats.Locked(ctx, j.by.UID) {
		verdict = policy.Password // somebody else may be at the keyboard
	}
	now := e.world.Now()
	p := pendingOf(j, plan, verdict, now.UnixMilli(), now.Add(e.Times.Expire).UnixMilli())
	if !e.write(j, func(r *journal.Record) bool {
		j.waiting, j.yes = &p, make(chan bool, 1)
		r.State, r.Title, r.Detail = api.StateWaiting, plan.Titles.Will, text.New("Onayını bekliyor.", "Waiting for you.")
		j.expiry = time.AfterFunc(e.Times.Expire, func() { e.withdraw(j, errExpired) })
		return true
	}) {
		return false
	}
	close(j.asked)
	e.Announce()
	if j.by.Direct {
		e.show(false)
	}
	select {
	case <-j.yes:
		return true
	case <-j.done:
		return false
	case <-ctx.Done():
		return !e.withdraw(j, context.Cause(ctx)) && !e.isSettled(j)
	}
}

// enough reports why the person should not be asked right now, if so.
func (e *Engine) enough(j *job) text.T {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tidy()
	if _, ok := e.refused[j.key]; ok && !j.by.Direct {
		return saidNoBefore
	}
	if len(e.noes[j.by.UID]) >= tiredAfter {
		return tired
	}
	waiting := 0
	for _, other := range e.jobs {
		if other.waiting != nil && other.by.UID == j.by.UID {
			waiting++
		}
	}
	if waiting >= e.policy.Approval.MaxWaiting {
		return tooMany
	}
	return text.T{}
}

func pendingOf(j *job, plan *action.Plan, verdict policy.Verdict, created, expires int64) api.Pending {
	p := api.Pending{ID: j.id, Created: created, Expires: expires, UID: j.by.UID, Title: plan.Titles.Will, Rows: plan.Rows, Undo: plan.Undo,
		Needs: api.NeedsHold, Asked: api.Asked{Who: text.Clean(j.by.Who, 40), Quote: j.reason}}
	if verdict == policy.Password {
		p.Needs = api.NeedsPassword
	}
	if p.Rows == nil {
		p.Rows = []api.Row{}
	}
	// The hash covers the request and everything the person reads.
	raw, _ := json.Marshal(struct {
		Request api.Request
		Undoes  string
		Shown   api.Pending
	}{j.req, j.undoes, p})
	sum := sha256.Sum256(raw)
	p.Hash = hex.EncodeToString(sum[:])
	return p
}

// Errors of an approval, in words for the approval screen.
type Decline struct{ Text text.T }

func (d *Decline) Error() string { return d.Text.EN }

func decline(tr, en string) error { return &Decline{text.New(tr, en)} }

var (
	errGone    = decline("Bu istek artık beklemiyor.", "This request is no longer waiting.")
	errOther   = decline("Ekrandaki istek değişmiş. Yeniden bak.", "The request on the screen has changed. Look again.")
	errChanged = decline("Bu sırada bilgisayarda bir şey değişti. Yeniden bak.", "Something on the computer has changed in the meantime. Look again.")
	errKind    = decline("Bu istek başka bir onay istiyor.", "This request needs another kind of approval.")
	errTwice   = decline("Bu onay zaten işleniyor.", "This approval is being handled already.")
)

// Approve lets a waiting job go on. It counts once, for exactly what was on the
// screen, given exactly the way that was asked for.
func (e *Engine) Approve(ctx context.Context, id, hash, with string) error {
	e.mu.Lock()
	j := e.find(id)
	switch {
	case j == nil || j.waiting == nil:
		e.mu.Unlock()
		return errGone
	case j.deciding:
		e.mu.Unlock()
		return errTwice
	case hash == "" || j.waiting.Hash != hash:
		e.mu.Unlock()
		return errOther
	case j.waiting.Needs != with:
		e.mu.Unlock()
		return errKind
	}
	shown := *j.waiting
	j.deciding = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		j.deciding = false
		e.mu.Unlock()
	}()

	if ok, err := e.seats.Present(ctx, j.by.UID); err != nil || !ok {
		e.withdraw(j, errAway)
		return errGone
	}
	// The computer may have changed since the question was asked. Work it out
	// again: only what was read may be done.
	plan, err := e.makePlan(ctx, j, true)
	if err != nil {
		o := e.failed(ctx, err)
		e.settle(j, o)
		return &Decline{o.detail}
	}
	verdict, why := e.decide(j, plan)
	switch {
	case !plan.Nothing.Empty():
		e.settle(j, outcome{state: api.StateDone, detail: plan.Nothing, output: plan.Nothing.EN})
		return &Decline{plan.Nothing}
	case verdict == policy.Refuse:
		e.settle(j, outcome{state: api.StateRefused, detail: why, reason: why.EN})
		return &Decline{why}
	}
	if verdict == policy.Run {
		verdict = policy.Hold // the rules became milder while the question was open
	}
	if e.seats.Locked(ctx, j.by.UID) {
		verdict = policy.Password
	}
	now := pendingOf(j, plan, verdict, shown.Created, shown.Expires)
	e.mu.Lock()
	defer e.mu.Unlock()
	if j.settled() || j.waiting == nil {
		return errGone
	}
	if now.Hash != shown.Hash && !(shown.Needs == api.NeedsPassword && sameBut(now, shown)) {
		j.waiting, j.plan = &now, plan
		go e.Announce()
		return errChanged
	}
	j.plan, j.approved, j.waiting = plan, true, nil
	if j.expiry != nil {
		j.expiry.Stop()
	}
	j.yes <- true
	go e.Announce()
	return nil
}

// sameBut reports whether two questions differ only in that the second one asked
// for more than is needed now, such as when the screen was unlocked meanwhile.
func sameBut(now, shown api.Pending) bool {
	now.Needs, now.Hash, shown.Hash = shown.Needs, "", ""
	a, err1 := json.Marshal(now)
	b, err2 := json.Marshal(shown)
	return err1 == nil && err2 == nil && string(a) == string(b)
}

// Refuse says no to a waiting job.
func (e *Engine) Refuse(id string) error {
	e.mu.Lock()
	j := e.find(id)
	if j == nil || j.waiting == nil {
		e.mu.Unlock()
		return errGone
	}
	e.mu.Unlock()
	if !e.withdraw(j, errSaidNo) {
		return errGone
	}
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refused[j.key] = now
	e.noes[j.by.UID] = append(e.noes[j.by.UID], now)
	return nil
}

// Announce hands out the list of questions. Whoever hears several lists hears
// the newest one last.
func (e *Engine) Announce() {
	e.asking.Lock()
	defer e.asking.Unlock()
	e.out.PendingChanged(e.allPending())
}

// Show opens the approval screen for a person who wants to see it.
func (e *Engine) Show(by Caller) error {
	if len(e.Pending(by)) == 0 {
		return ErrUnknown
	}
	e.show(true)
	return nil
}

// show is limited, because it takes the screen away from whatever is on it.
func (e *Engine) show(wanted bool) {
	pause := 10 * time.Second
	if wanted {
		pause = time.Second
	}
	e.mu.Lock()
	ok := time.Since(e.shown) > pause
	if ok {
		e.shown = time.Now()
	}
	e.mu.Unlock()
	if ok {
		e.out.Show()
	}
}

// Leave settles what a person asked for who is no longer there.
func (e *Engine) Leave(ctx context.Context) {
	for _, p := range e.allPending() {
		if ok, err := e.seats.Present(ctx, p.UID); err == nil && !ok {
			e.mu.Lock()
			j := e.find(p.ID)
			e.mu.Unlock()
			if j != nil {
				e.withdraw(j, errAway)
			}
		}
	}
}

// IsDecline returns what to tell the person about a failed approval.
func IsDecline(err error) (text.T, bool) {
	var d *Decline
	if errors.As(err, &d) {
		return d.Text, true
	}
	return text.T{}, false
}
