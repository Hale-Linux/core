package server

import (
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/grants"
	"github.com/Hale-Linux/core/internal/mood"
	"github.com/Hale-Linux/core/internal/policy"
)

const (
	maxOpen     = 64 // connections of one socket at once
	maxOpenEach = 16 // of one person
)

// Server is everything around the engine. It passes on what the engine reports.
type Server struct {
	Engine  *engine.Engine
	Log     *slog.Logger
	Version string
	// Mood writes down how the desktop of a person looks.
	Mood func(uid uint32, word string) error
	// Grants is what people allowed their widgets.
	Grants *grants.Keeper
	// Start starts the approval screen when it is wanted and not there.
	Start func() error
	// Who names a caller; tests put something else in its place.
	Who func(uid uint32, pid int32) engine.Caller

	mu       sync.Mutex
	open     int       // connections
	last     time.Time // when somebody last wanted something
	screens  map[*screen]bool
	showBy   time.Time // a screen that comes before this is told to open
	starting time.Time
	bus      *Bus
}

// New prepares a server. Engine has to be set before anything is served.
func New(log *slog.Logger, version string) *Server {
	return &Server{Log: log, Version: version, Who: callerOf, Mood: func(uint32, string) error { return mood.ErrNobody }, screens: map[*screen]bool{}, last: time.Now()}
}

// Idle reports whether nobody has needed the service for a while.
func (s *Server) Idle(d time.Duration) bool {
	s.mu.Lock()
	quiet := s.open == 0 && time.Since(s.last) >= d
	s.mu.Unlock()
	return quiet && !s.Engine.Busy()
}

func (s *Server) touch() {
	s.mu.Lock()
	s.last = time.Now()
	s.mu.Unlock()
}

// GrantsChanged tells everybody whose grants are different now, and not which.
func (s *Server) GrantsChanged(uid uint32) { s.signal("WidgetGrantsChanged", uid) }

// EventsChanged implements engine.Listener.
func (s *Server) EventsChanged() { s.signal("EventsChanged") }

// ModeChanged implements engine.Listener.
func (s *Server) ModeChanged(m policy.Mode) { s.signal("ModeChanged", string(m)) }

// PendingChanged implements engine.Listener.
func (s *Server) PendingChanged(q engine.Questions) {
	for _, one := range s.allScreens() {
		one.send(message{Event: "pending", Items: &q.Items, Locked: q.Locked})
	}
	s.signal("PendingChanged", uint32(q.Count))
}

func (s *Server) signal(name string, args ...any) {
	s.mu.Lock()
	b := s.bus
	s.mu.Unlock()
	if b != nil {
		b.emit(name, args...)
	}
}

// gate limits how many connections of a socket are open and counts them.
type gate struct {
	net.Listener
	server *Server
	// only lets nobody in but this uid; negative lets everybody in.
	only int64

	// guarded by Server.mu
	open int
	each map[uint32]int
}

func (s *Server) gate(l net.Listener, only int64) *gate {
	return &gate{Listener: l, server: s, only: only, each: map[uint32]int{}}
}

type guarded struct {
	net.Conn
	uid  uint32
	pid  int32
	once sync.Once
	gate *gate
}

func (c *guarded) Close() error {
	c.once.Do(func() { c.gate.leave(c.uid) })
	return c.Conn.Close()
}

// Accept implements net.Listener. Whoever may not come in is sent away at once.
func (g *gate) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		cred, err := peer(c)
		if err != nil || (g.only >= 0 && int64(cred.Uid) != g.only) || !g.enter(cred.Uid) {
			c.Close()
			continue
		}
		return &guarded{Conn: c, uid: cred.Uid, pid: cred.Pid, gate: g}, nil
	}
}

func (g *gate) enter(uid uint32) bool {
	g.server.mu.Lock()
	defer g.server.mu.Unlock()
	if g.open >= maxOpen || g.each[uid] >= maxOpenEach {
		return false
	}
	g.open++
	g.each[uid]++
	g.server.open++
	g.server.last = time.Now()
	return true
}

func (g *gate) leave(uid uint32) {
	g.server.mu.Lock()
	defer g.server.mu.Unlock()
	g.open--
	if g.each[uid]--; g.each[uid] <= 0 {
		delete(g.each, uid)
	}
	g.server.open--
	g.server.last = time.Now()
}
