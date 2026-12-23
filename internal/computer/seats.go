package computer

import (
	"context"
	"strings"

	"github.com/godbus/dbus/v5"
)

const (
	loginName = "org.freedesktop.login1"
	loginPath = dbus.ObjectPath("/org/freedesktop/login1")
)

// Seats knows who sits at the computer, from systemd-logind.
type Seats struct {
	Conn *dbus.Conn
	*People
}

// session is what matters about a login.
type session struct {
	uid            uint32
	seat           string
	class          string
	remote, active bool
	locked         bool
	closing        bool
}

// person reports whether somebody works in this session, as opposed to the
// login screen, a service or a manager without a screen.
func (s session) person() bool {
	return s.uid >= 1000 && s.seat != "" && !s.remote && !s.closing && strings.HasPrefix(s.class, "user")
}

func (s *Seats) sessions(ctx context.Context) ([]session, error) {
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
			continue // it ended while we were looking
		}
		is := func(name string) bool { b, _ := p[name].Value().(bool); return b }
		all = append(all, session{uid: row.UID, seat: row.Seat, class: str(p["Class"]), remote: is("Remote"), active: is("Active"),
			locked: is("LockedHint"), closing: str(p["State"]) == "closing"})
	}
	return all, nil
}

// Present implements engine.Seats.
func (s *Seats) Present(ctx context.Context, uid uint32) (bool, error) {
	all, err := s.sessions(ctx)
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

// Locked implements engine.Seats. When it cannot be found out, it is locked.
func (s *Seats) Locked(ctx context.Context, uid uint32) bool {
	all, err := s.sessions(ctx)
	return err != nil || locked(all, uid)
}

// locked reports whether whoever is at the keyboard would have to log in first.
func locked(all []session, uid uint32) bool {
	mine := false
	for _, s := range all {
		if s.active && (s.class == "greeter" || s.class == "lock-screen") {
			return true
		}
		if s.uid == uid && s.person() {
			mine = true
			if s.locked {
				return true
			}
		}
	}
	return !mine
}
