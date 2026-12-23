// Package worldtest is a computer that does not exist, with two people who sit
// at it. Tests of everything above the actions use it.
package worldtest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/policy"
)

// People of this computer.
const (
	Deniz = 1000 // administers it
	Ada   = 1001 // administers it, too
	Child = 1002 // does not
)

// Computer pretends to be services, a firewall, power modes and sessions. Tests
// change its fields while they hold Mu.
type Computer struct {
	Mu       sync.Mutex
	Services map[string]*action.Unit
	Ports    []string
	Profile  string // of power
	Away     map[uint32]bool
	Screen   map[uint32]bool // locked
	Boom     bool            // the next look at a service crashes
	Gate     chan struct{}   // changes of services wait for it when set
	changes  []string
}

// New returns a computer with a few services.
func New() *Computer {
	c := &Computer{Profile: "balanced", Away: map[uint32]bool{}, Screen: map[uint32]bool{}, Services: map[string]*action.Unit{
		"bluetooth.service": {ID: "bluetooth.service", Load: "loaded", Active: "active", File: "enabled"},
		"cups.service":      {ID: "cups.service", Load: "loaded", Active: "inactive", File: "disabled"},
		"haled.service":     {ID: "haled.service", Load: "loaded", Active: "active", File: "enabled"},
		"polkit.service":    {ID: "polkit.service", Load: "loaded", Active: "active", File: "static"},
	}}
	for i := range 20 {
		name := string(rune('a'+i)) + ".service"
		c.Services[name] = &action.Unit{ID: name, Load: "loaded", Active: "active", File: "enabled"}
	}
	return c
}

// World is this computer as actions see it.
func (c *Computer) World(t testing.TB, p *policy.Policy) *action.World {
	return &action.World{Policy: p, Units: c, Programs: c, Firewall: c, Power: power{c}, People: c, Root: t.TempDir(), Now: time.Now, NewID: id.New,
		Subvolume: func(string) bool { return false }}
}

// With changes something while nobody looks.
func (c *Computer) With(do func()) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	do()
}

func (c *Computer) did(what string) { c.With(func() { c.changes = append(c.changes, what) }) }

// Done lists what was really changed, in order.
func (c *Computer) Done() []string {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return slices.Clone(c.changes)
}

// Unit implements action.Units.
func (c *Computer) Unit(_ context.Context, name string) (action.Unit, error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	if c.Boom {
		panic("boom")
	}
	if u := c.Services[name]; u != nil {
		return *u, nil
	}
	return action.Unit{ID: name, Load: "not-found"}, nil
}

// Similar implements action.Units.
func (c *Computer) Similar(context.Context, string) []string { return nil }

// Change implements action.Units.
func (c *Computer) Change(ctx context.Context, verb, name string) error {
	c.Mu.Lock()
	gate := c.Gate
	c.Mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.did(verb + " " + name)
	c.With(func() {
		switch u := c.Services[name]; verb {
		case "stop":
			u.Active = "inactive"
		case "start", "restart":
			u.Active = "active"
		case "enable":
			u.File = "enabled"
		case "disable":
			u.File = "disabled"
		}
	})
	return nil
}

// Run implements action.Programs. Only a few programs exist here.
func (c *Computer) Run(_ context.Context, p action.Program) (string, error) {
	switch p.Args[0] {
	case "/usr/bin/ss", "/usr/bin/journalctl":
		return "", nil
	case "/usr/bin/systemctl":
		return "LoadState=not-found\n", nil
	}
	return "", errors.New("there is no " + p.Args[0])
}

// Zone implements action.Firewall.
func (c *Computer) Zone(context.Context) (action.Zone, error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return action.Zone{Name: "public", Ports: slices.Clone(c.Ports)}, nil
}

// Port implements action.Firewall.
func (c *Computer) Port(_ context.Context, _, port, proto string, open bool) error {
	verb := map[bool]string{true: "open ", false: "close "}[open]
	c.did(verb + port + "/" + proto)
	c.With(func() {
		c.Ports = slices.DeleteFunc(c.Ports, func(p string) bool { return p == port+"/"+proto })
		if open {
			c.Ports = append(c.Ports, port+"/"+proto)
		}
	})
	return nil
}

type power struct{ c *Computer }

func (p power) Profile(context.Context) (string, []string, error) {
	p.c.Mu.Lock()
	defer p.c.Mu.Unlock()
	return p.c.Profile, []string{"balanced", "power-saver", "performance"}, nil
}

func (p power) SetProfile(_ context.Context, name string) error {
	p.c.did("power " + name)
	p.c.With(func() { p.c.Profile = name })
	return nil
}

// Person implements action.People.
func (c *Computer) Person(uid uint32) (action.Person, error) {
	name := map[uint32]string{Deniz: "deniz", Ada: "ada", Child: "child"}[uid]
	if name == "" {
		return action.Person{}, errors.New("nobody")
	}
	return action.Person{UID: uid, GID: uid, Name: name, Home: strings.Join([]string{"/var/home", name}, "/")}, nil
}

// Present implements engine.Seats.
func (c *Computer) Present(_ context.Context, uid uint32) (bool, error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return !c.Away[uid], nil
}

// Locked implements engine.Seats.
func (c *Computer) Locked(_ context.Context, uid uint32) bool {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return c.Screen[uid]
}

// Admin implements engine.Seats.
func (c *Computer) Admin(uid uint32) bool { return uid != Child }
