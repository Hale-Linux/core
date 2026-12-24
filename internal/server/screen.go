package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/engine"
	"github.com/Hale-Linux/core/internal/text"
)

// screen is a connection of hale-approve, the only place where anything can be
// approved. It runs as root and outside of every session.
type screen struct {
	server *Server
	conn   net.Conn
	out    chan message
	gone   chan struct{}
	busy   chan struct{} // limits how many answers are worked on at once
}

// message is one line to the approval screen.
type message struct {
	Event string         `json:"ev"` // pending, show, result
	Items *[]api.Pending `json:"items,omitempty"`
	// Locked is there instead of items while the screen of a person is locked.
	Locked *api.Locked `json:"locked,omitempty"`
	ID     string      `json:"id,omitempty"`
	OK     *bool       `json:"ok,omitempty"`
	Text   *text.T     `json:"text,omitempty"`
}

// order is one line from the approval screen.
type order struct {
	Op   string `json:"op"` // subscribe, approve, refuse, reveal
	ID   string `json:"id"`
	Hash string `json:"hash"`
	With string `json:"with"` // hold, password
	UID  uint32 `json:"uid"`  // whose password was right
}

// ServeScreens talks to approval screens until l is closed. Whoever is not uid
// is sent away.
func (s *Server) ServeScreens(l net.Listener, uid uint32) error {
	g := s.gate(l, int64(uid))
	for {
		c, err := g.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
		one := &screen{server: s, conn: c, out: make(chan message, 32), gone: make(chan struct{}), busy: make(chan struct{}, 4)}
		go one.write()
		go one.read()
	}
}

func (c *screen) write() {
	defer c.conn.Close()
	for {
		select {
		case m := <-c.out:
			raw, err := json.Marshal(m)
			if err != nil {
				c.server.Log.Error("cannot describe a request", "error", err)
				return
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := c.conn.Write(append(raw, '\n')); err != nil {
				return
			}
		case <-c.gone:
			return
		}
	}
}

func (c *screen) read() {
	defer func() {
		c.server.mu.Lock()
		delete(c.server.screens, c)
		c.server.mu.Unlock()
		close(c.gone)
		c.server.Engine.Cover()
	}()
	lines := bufio.NewScanner(c.conn)
	lines.Buffer(make([]byte, 4<<10), maxBody)
	for lines.Scan() {
		c.server.touch()
		var o order
		if err := json.Unmarshal(lines.Bytes(), &o); err != nil {
			c.server.Log.Warn("the approval screen said something strange", "error", err)
			return
		}
		switch o.Op {
		case "subscribe":
			c.subscribe()
		case "reveal":
			c.server.Engine.Reveal(o.UID)
		case "approve", "refuse":
			c.busy <- struct{}{}
			go func() {
				defer func() { <-c.busy }()
				c.answer(o)
			}()
		default:
			c.server.Log.Warn("the approval screen wants something unknown", "op", text.Clean(o.Op, 40))
			return
		}
	}
}

func (c *screen) subscribe() {
	s := c.server
	s.mu.Lock()
	s.screens[c] = true
	show := time.Now().Before(s.showBy)
	s.showBy = time.Time{}
	s.mu.Unlock()
	s.Engine.Announce()
	if show {
		c.send(message{Event: "show"})
	}
}

func (c *screen) answer(o order) {
	var err error
	said := text.New("Tamam, hiçbir şey değişmedi.", "All right, nothing was changed.")
	if o.Op == "approve" {
		said = text.New("Onayladın, yapılıyor.", "Approved, working on it.")
		err = c.server.Engine.Approve(context.Background(), o.ID, o.Hash, o.With)
	} else {
		err = c.server.Engine.Refuse(o.ID)
	}
	ok := err == nil
	if !ok {
		var known bool
		if said, known = engine.IsDecline(err); !known {
			c.server.Log.Error("an approval could not be handled", "error", err)
			said = text.New("Beklenmeyen bir hata oldu.", "Something unexpected went wrong.")
		}
	}
	c.send(message{Event: "result", ID: o.ID, OK: &ok, Text: &said})
}

// send never waits: a screen that does not read is of no use to anybody.
func (c *screen) send(m message) {
	select {
	case c.out <- m:
	case <-c.gone:
	default:
		c.server.Log.Warn("the approval screen does not listen")
		c.conn.Close()
	}
}

func (s *Server) allScreens() []*screen {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := make([]*screen, 0, len(s.screens))
	for c := range s.screens {
		all = append(all, c)
	}
	return all
}

// Show implements engine.Listener: it brings the approval screen up, and starts
// it when it is not there.
func (s *Server) Show() {
	all := s.allScreens()
	for _, c := range all {
		c.send(message{Event: "show"})
	}
	if len(all) > 0 || s.Start == nil {
		return
	}
	s.mu.Lock()
	s.showBy = time.Now().Add(20 * time.Second)
	again := time.Since(s.starting) < 5*time.Second
	if !again {
		s.starting = time.Now()
	}
	s.mu.Unlock()
	if again {
		return
	}
	go func() {
		if err := s.Start(); err != nil {
			s.Log.Error("the approval screen cannot be started", "error", err)
		}
	}()
}
