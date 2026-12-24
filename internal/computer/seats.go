package computer

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/action"
)

const (
	loginName = "org.freedesktop.login1"
	loginPath = dbus.ObjectPath("/org/freedesktop/login1")

	// A session that is older than this when haled first sees it may have been locked
	// before, and nobody can tell.
	oldSession = time.Minute
)

// Seats knows who sits at the computer, from systemd-logind. It remembers that a
// session was locked: logind believes its owner, and so every program of theirs,
// that it is open again. Here only a password counts, or a new login.
type Seats struct {
	Conn *dbus.Conn
	*People

	mu     sync.Mutex
	looked bool
	logins map[dbus.ObjectPath]*login
	front  map[string]uint32 // who was in front last, by seat; 0 is nobody
	gate   map[string]bool   // the login screen is in front, by seat
}

// session is what logind says about a login.
type session struct {
	path           dbus.ObjectPath
	uid            uint32
	seat           string
	class          string
	since          time.Time
	remote, active bool
	locked         bool
	closing        bool
}

// login is what is remembered about a session.
type login struct {
	uid    uint32
	seat   string
	person bool
	shut   bool // its lock screen is there, as logind has it
	locked bool // nobody has proved since to be that person
	above  bool // somebody has, but on top of the lock screen
}

// person reports whether somebody works in this session, as opposed to the
// login screen, a service or a manager without a screen.
func (s session) person() bool {
	return s.uid >= 1000 && s.seat != "" && !s.remote && !s.closing && strings.HasPrefix(s.class, "user")
}

// look asks logind for the sessions and remembers what is new.
func (s *Seats) look(ctx context.Context) ([]session, error) {
	var rows []struct {
		ID   string
		UID  uint32
		User string
		Seat string
		Path dbus.ObjectPath
	}
	if err := s.Conn.Object(loginName, loginPath).CallWithContext(ctx, loginName+".Manager.ListSessions", 0).Store(&rows); err != nil {
		return nil, err
	}
	var all []session
	for _, row := range rows {
		if row.Seat == "" {
			continue
		}
		var p map[string]dbus.Variant
		if err := s.Conn.Object(loginName, row.Path).CallWithContext(ctx, getAll, 0, loginName+".Session").Store(&p); err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			continue // it ended while we were looking
		}
		is := func(name string) bool { b, _ := p[name].Value().(bool); return b }
		since, _ := p["Timestamp"].Value().(uint64)
		all = append(all, session{path: row.Path, uid: row.UID, seat: row.Seat, class: str(p["Class"]), since: time.UnixMicro(int64(since)),
			remote: is("Remote"), active: is("Active"), locked: is("LockedHint"), closing: str(p["State"]) == "closing"})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remember(all, time.Now())
	return all, nil
}

// remember compares the sessions with how they were before. The caller holds the
// lock, here and below.
func (s *Seats) remember(all []session, now time.Time) {
	before, gate := s.logins, map[string]bool{}
	s.logins = map[dbus.ObjectPath]*login{}
	if s.front == nil {
		s.front = map[string]uint32{}
	}
	for _, one := range all {
		l := before[one.path]
		if l == nil {
			l = &login{locked: !s.looked && now.Sub(one.since) > oldSession}
		}
		if one.locked && !l.shut {
			l.locked = true
		}
		l.uid, l.seat, l.person, l.shut = one.uid, one.seat, one.person(), one.locked
		s.logins[one.path] = l
		switch {
		case !one.active:
			// While the approval screen covers everything nobody is.
		case one.class == "greeter" || one.class == "lock-screen":
			gate[one.seat], s.front[one.seat] = true, 0
		case one.person():
			s.front[one.seat] = one.uid
		}
	}
	for path, l := range s.logins {
		// Behind the login screen is nobody who has proved anything.
		if gate[l.seat] && !s.gate[l.seat] && before[path] != nil {
			l.locked = true
		}
	}
	s.looked, s.gate = true, gate
}

// standing says how a person stands, from the sessions and what is remembered.
func (s *Seats) standing(all []session, uid uint32) action.Standing {
	var st action.Standing
	people, front := map[uint32]bool{}, false
	for _, one := range all {
		if !one.person() {
			continue
		}
		people[one.uid] = true
		if one.uid == uid {
			st.Here = true
			st.Locked = st.Locked || s.logins[one.path] == nil || s.logins[one.path].locked
			front = front || s.front[one.seat] == uid
		}
	}
	if !st.Here {
		st.Locked = true
	}
	if len(people) > 1 {
		st.Behind = !front
		if p, err := s.Person(uid); err == nil {
			st.Account = p.Name
		}
	}
	return st
}

// Standing implements engine.Seats.
func (s *Seats) Standing(ctx context.Context, uid uint32) (action.Standing, error) {
	all, err := s.look(ctx)
	if err != nil {
		return action.Standing{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.standing(all, uid), nil
}

// Present implements engine.Seats.
func (s *Seats) Present(ctx context.Context, uid uint32) (bool, error) {
	all, err := s.look(ctx)
	if err != nil {
		return false, err
	}
	return present(all, uid), nil
}

// present reports whether a person sits here: their session is in front, or
// nobody else's is. The latter is so while the approval screen, which is not
// part of any session, covers it.
func present(all []session, uid uint32) bool {
	for _, mine := range all {
		if mine.uid != uid || !mine.person() {
			continue
		}
		other := false
		for _, s := range all {
			other = other || s.seat == mine.seat && s.active && s.uid != uid && s.person()
		}
		if mine.active || !other {
			return true
		}
	}
	return false
}

// Reveal implements engine.Seats: somebody at the keyboard has just given the
// password of a person.
func (s *Seats) Reveal(uid uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.logins {
		if l.uid == uid {
			l.locked, l.above = false, l.shut
		}
	}
}

// Cover implements engine.Seats: the approval screen has closed. What was locked
// below it still is.
func (s *Seats) Cover() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.logins {
		l.locked, l.above = l.locked || l.above || l.shut, false
	}
}

// Empty reports whether nobody is logged in.
func (s *Seats) Empty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.logins {
		if l.person {
			return false
		}
	}
	return true
}

// Follow keeps an eye on the sessions until ctx ends: a screen can be locked and
// open again before anybody asks. It calls changed when something is different.
func (s *Seats) Follow(ctx context.Context, changed func()) error {
	signals := make(chan *dbus.Signal, 64)
	s.Conn.Signal(signals)
	from := dbus.WithMatchSender(loginName)
	for _, match := range [][]dbus.MatchOption{
		{from, dbus.WithMatchInterface(loginName + ".Manager")},
		{from, dbus.WithMatchInterface(loginName + ".Session"), dbus.WithMatchMember("Lock")},
		{from, dbus.WithMatchInterface("org.freedesktop.DBus.Properties"), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, loginName+".Session")},
	} {
		if err := s.Conn.AddMatchSignal(match...); err != nil {
			return err
		}
	}
	look := func() error {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, err := s.look(ctx)
		return err
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case one, ok := <-signals:
				if !ok {
					return
				}
				if s.hear(one) {
					_ = look() // whoever asks next looks again
					changed()
				}
			}
		}
	}()
	return look()
}

// hear takes in what logind says and reports whether that is news. Nothing that is
// said here can open anything.
func (s *Seats) hear(one *dbus.Signal) bool {
	switch one.Name {
	case loginName + ".Manager.SessionNew", loginName + ".Manager.SessionRemoved":
		return true
	case loginName + ".Manager.PrepareForSleep":
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, l := range s.logins {
			l.locked = l.locked || l.shut // also what somebody has opened above the lock screen
		}
		return true
	case loginName + ".Session.Lock":
		s.lock(one.Path)
		return true
	case "org.freedesktop.DBus.Properties.PropertiesChanged":
		if len(one.Body) < 2 || one.Body[0] != loginName+".Session" {
			return false
		}
		now, _ := one.Body[1].(map[string]dbus.Variant)
		if on, _ := now["LockedHint"].Value().(bool); on {
			s.lock(one.Path)
		}
		for _, name := range []string{"LockedHint", "Active", "State"} {
			if _, ok := now[name]; ok {
				return true
			}
		}
	}
	return false
}

func (s *Seats) lock(path dbus.ObjectPath) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.logins[path]; l != nil {
		l.locked = true
	} else if s.logins != nil {
		s.logins[path] = &login{locked: true}
	}
}
