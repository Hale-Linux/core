package computer

import (
	"context"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/bustest"
	"github.com/Hale-Linux/core/internal/dbusx"
)

const deniz, ada = 1000, 1001

var mine = session{path: "/s/mine", uid: deniz, seat: "seat0", class: "user", active: true}

func with(f func(*session)) session { s := mine; f(&s); return s }

var (
	hers   = session{path: "/s/hers", uid: ada, seat: "seat0", class: "user", active: true}
	login0 = session{path: "/s/gate", uid: 42, seat: "seat0", class: "greeter", active: true}
	behind = with(func(s *session) { s.active = false })
	shut   = with(func(s *session) { s.locked = true })
)

func TestWhoSitsHere(t *testing.T) {
	for _, c := range []struct {
		name    string
		all     []session
		present bool
		want    action.Standing
	}{
		{"at the computer", []session{mine}, true, action.Standing{Here: true}},
		{"early", []session{with(func(s *session) { s.class = "user-early" })}, true, action.Standing{Here: true}},
		{"locked", []session{shut}, true, action.Standing{Here: true, Locked: true}},
		{"nobody", nil, false, action.Standing{Locked: true}},
		{"from outside", []session{with(func(s *session) { s.remote = true })}, false, action.Standing{Locked: true}},
		{"without a screen", []session{with(func(s *session) { s.seat = "" })}, false, action.Standing{Locked: true}},
		{"logging out", []session{with(func(s *session) { s.closing = true })}, false, action.Standing{Locked: true}},
		{"only the service manager", []session{with(func(s *session) { s.class = "manager" })}, false, action.Standing{Locked: true}},
		{"the approval screen is in front", []session{behind}, true, action.Standing{Here: true}},
		{"somebody else is in front", []session{behind, hers}, false, action.Standing{Here: true, Behind: true, Account: "deniz"}},
		{"somebody else at another screen", []session{mine, with(func(s *session) { s.path, s.uid, s.seat = "/s/x", ada, "seat1" })}, true, action.Standing{Here: true, Account: "deniz"}},
		{"only somebody else", []session{hers}, false, action.Standing{Locked: true}},
	} {
		if got := present(c.all, deniz); got != c.present {
			t.Errorf("%s: present %t", c.name, got)
		}
		s := &Seats{People: people(t), looked: true}
		s.remember(c.all, time.Now())
		if got := s.standing(c.all, deniz); got != c.want {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

// What happens one after the other, and how it stands then.
func TestLockIsRemembered(t *testing.T) {
	hour := time.Now().Add(-time.Hour)
	for name, c := range map[string]struct {
		steps  []any // sessions, or what is done
		locked bool
		behind bool
	}{
		"a new login":                                      {steps: []any{[]session{}, []session{mine}}},
		"it was locked and open again":                     {steps: []any{[]session{mine}, []session{shut}, []session{mine}}, locked: true},
		"the password was given":                           {steps: []any{[]session{mine}, []session{shut}, []session{mine}, "reveal", []session{mine}}},
		"it was locked once more":                          {steps: []any{[]session{mine}, []session{shut}, []session{mine}, "reveal", []session{shut}, []session{mine}}, locked: true},
		"above the lock screen":                            {steps: []any{[]session{mine}, []session{shut}, "reveal", []session{shut}}},
		"above it, and the screen closes":                  {steps: []any{[]session{mine}, []session{shut}, "reveal", []session{shut}, "cover"}, locked: true},
		"above it, and a program opens it":                 {steps: []any{[]session{mine}, []session{shut}, "reveal", []session{mine}, "cover"}, locked: true},
		"above it, and then sleep":                         {steps: []any{[]session{mine}, []session{shut}, "reveal", "sleep"}, locked: true},
		"the screen closes on an open one":                 {steps: []any{[]session{mine}, []session{shut}, []session{mine}, "reveal", "cover"}},
		"sleep without a lock":                             {steps: []any{[]session{mine}, "sleep", []session{mine}}},
		"the signal came first":                            {steps: []any{[]session{mine}, "lock", []session{mine}}, locked: true},
		"behind the login screen":                          {steps: []any{[]session{mine}, []session{behind, login0}, []session{mine}}, locked: true},
		"behind it, with the password":                     {steps: []any{[]session{mine}, []session{behind, login0}, "reveal", []session{behind}}},
		"back at the login screen":                         {steps: []any{[]session{mine}, []session{behind, login0}, "reveal", []session{behind}, []session{behind, login0}}, locked: true},
		"logged in from the login screen":                  {steps: []any{[]session{login0}, []session{behind, login0}, []session{mine}}},
		"another login of the same person":                 {steps: []any{[]session{mine}, []session{shut}, []session{mine, with(func(s *session) { s.path = "/s/3" })}}, locked: true},
		"logged out and in again":                          {steps: []any{[]session{mine}, []session{shut}, []session{}, []session{with(func(s *session) { s.path = "/s/3" })}}},
		"haled came late":                                  {steps: []any{[]session{with(func(s *session) { s.since = hour })}}, locked: true},
		"haled came late, with the password":               {steps: []any{[]session{with(func(s *session) { s.since = hour })}, "reveal", []session{with(func(s *session) { s.since = hour })}}},
		"haled came with the login":                        {steps: []any{[]session{with(func(s *session) { s.since = time.Now().Add(-10 * time.Second) })}}},
		"she took over, and the approval screen covers it": {steps: []any{[]session{mine}, []session{behind, hers}, []session{behind, with(func(s *session) { *s = hers; s.active = false })}}, behind: true},
		"he came back, and the approval screen covers it":  {steps: []any{[]session{behind, hers}, []session{mine, with(func(s *session) { *s = hers; s.active = false })}, []session{behind, with(func(s *session) { *s = hers; s.active = false })}}},
	} {
		s := &Seats{People: people(t)}
		var all []session
		for _, step := range c.steps {
			switch step {
			case "reveal":
				s.Reveal(deniz)
				continue
			case "cover":
				s.Cover()
				continue
			case "sleep":
				s.hear(&dbus.Signal{Name: loginName + ".Manager.PrepareForSleep", Body: []any{true}})
				continue
			case "lock":
				s.hear(&dbus.Signal{Name: loginName + ".Session.Lock", Path: mine.path})
				continue
			}
			all = step.([]session)
			for i := range all {
				if all[i].since.IsZero() {
					all[i].since = time.Now()
				}
			}
			s.remember(all, time.Now())
		}
		if got := s.standing(all, deniz); got.Locked != c.locked || got.Behind != c.behind || !got.Here {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// login1 pretends to be logind.
type login1 struct {
	mu   sync.Mutex
	rows map[string]dbus.ObjectPath
}

func (l *login1) ListSessions() ([]struct {
	ID   string
	UID  uint32
	User string
	Seat string
	Path dbus.ObjectPath
}, *dbus.Error) {
	type row = struct {
		ID   string
		UID  uint32
		User string
		Seat string
		Path dbus.ObjectPath
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	rows := []row{{"3", 1000, "deniz", "", "/s/3"}, {"4", 1001, "ada", "seat0", "/s/gone"}}
	for id, path := range l.rows {
		rows = append(rows, row{id, 1000, "deniz", "seat0", path})
	}
	return rows, nil
}

func TestAsksLogind(t *testing.T) {
	bus := bustest.New(t)
	conn := bus.Own(loginName)
	l := &login1{rows: map[string]dbus.ObjectPath{"2": "/s/2"}}
	if err := conn.Export(l, loginPath, loginName+".Manager"); err != nil {
		t.Fatal(err)
	}
	open := map[string]any{"Class": "user", "Active": true, "Remote": false, "LockedHint": false, "State": "active", "Timestamp": uint64(time.Now().UnixMicro())}
	p, err := dbusx.ExportProperties(conn, "/s/2", loginName+".Session", open)
	if err != nil {
		t.Fatal(err)
	}
	s := &Seats{Conn: bus.Connect(), People: people(t)}
	news := make(chan bool, 100)
	if err := s.Follow(t.Context(), func() { news <- true }); err != nil {
		t.Fatal(err)
	}
	stands := func(uid uint32, want action.Standing) {
		t.Helper()
		if got, err := s.Standing(t.Context(), uid); err != nil || got != want {
			t.Errorf("%d: %+v, %v", uid, got, err)
		}
	}
	hears := func() {
		t.Helper()
		select {
		case <-news:
		case <-time.After(5 * time.Second):
			t.Fatal("nothing is heard")
		}
	}
	if ok, err := s.Present(t.Context(), 1000); !ok || err != nil || s.Empty() {
		t.Errorf("present %t, %v", ok, err)
	}
	stands(1000, action.Standing{Here: true})
	stands(1001, action.Standing{Locked: true})

	// A program of the person opens it again before anybody asks.
	if err := p.Update(map[string]any{"LockedHint": true}); err != nil {
		t.Fatal(err)
	}
	if err := p.Update(map[string]any{"LockedHint": false}); err != nil {
		t.Fatal(err)
	}
	hears()
	hears()
	stands(1000, action.Standing{Here: true, Locked: true})
	s.Reveal(1000)
	stands(1000, action.Standing{Here: true})

	// The desktop is told to lock the screen and does not say that it has.
	if err := conn.Emit("/s/2", loginName+".Session.Lock"); err != nil {
		t.Fatal(err)
	}
	hears()
	stands(1000, action.Standing{Here: true, Locked: true})

	// Somebody logs in anew.
	again := maps.Clone(open)
	if _, err := dbusx.ExportProperties(conn, "/s/5", loginName+".Session", again); err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	l.rows = map[string]dbus.ObjectPath{"5": "/s/5"}
	l.mu.Unlock()
	for _, name := range []string{"SessionRemoved", "SessionNew"} {
		if err := conn.Emit(loginPath, loginName+".Manager."+name, "5", dbus.ObjectPath("/s/5")); err != nil {
			t.Fatal(err)
		}
		hears()
	}
	stands(1000, action.Standing{Here: true})
	l.mu.Lock()
	l.rows = nil
	l.mu.Unlock()
	stands(1000, action.Standing{Locked: true})
	if !s.Empty() {
		t.Error("nobody is logged in")
	}

	conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if ok, err := s.Present(ctx, 1000); ok || err == nil {
		t.Error("without logind nobody is let in")
	}
	if _, err := s.Standing(ctx, 1000); err == nil {
		t.Error("without logind nobody knows")
	}
}
