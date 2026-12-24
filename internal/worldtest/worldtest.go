// Package worldtest is a computer that does not exist, with two people who sit
// at it. Tests of everything above the actions use it.
package worldtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/action"
	"github.com/Hale-Linux/core/internal/grants"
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
	Screen   map[uint32]bool // was locked, and nobody has given the password since
	Shut     map[uint32]bool // the lock screen is still there
	Front    uint32          // of two people who are logged in; 0 while there is one
	Boom     bool            // the next look at a service crashes
	Gate     chan struct{}   // changes of services wait for it when set
	// Newer is the version of the system that the update server has; without it there
	// is no server and no bootc. Looking there waits for Server when that is set, and
	// a download says how far it is with Lines until that is closed.
	Newer  string
	Server chan struct{}
	Points bool // restore points can be made
	Lines  chan string
	next   string // the version that starts next
	loaded string // the version that was only downloaded
	// Surprise is what the server hands out instead of what it showed, once.
	Surprise string
	changes  []string
}

// New returns a computer with a few services.
func New() *Computer {
	c := &Computer{Profile: "balanced", Away: map[uint32]bool{}, Screen: map[uint32]bool{}, Shut: map[uint32]bool{}, Services: map[string]*action.Unit{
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
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "var/home/deniz"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &action.World{Policy: p, Units: c, Programs: c, Firewall: c, Power: power{c}, People: c, Root: root, Now: time.Now, NewID: id.New,
		Grants:    &grants.Keeper{Dir: filepath.Join(root, "grants")},
		Subvolume: func(string) bool { c.Mu.Lock(); defer c.Mu.Unlock(); return c.Points }}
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
	if err := c.wait(ctx, func() chan struct{} { return c.Gate }); err != nil {
		return err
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

// wait returns when a gate opens, at once when there is none.
func (c *Computer) wait(ctx context.Context, which func() chan struct{}) error {
	c.Mu.Lock()
	gate := which()
	c.Mu.Unlock()
	if gate == nil {
		return nil
	}
	select {
	case <-gate:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// bootc is as much of the program as an update needs.
func (c *Computer) bootc(ctx context.Context, p action.Program) (string, error) {
	c.Mu.Lock()
	newer, next, loaded, lines := c.Newer, c.next, c.loaded, c.Lines
	c.Mu.Unlock()
	switch {
	case newer == "":
		return "", errors.New("there is no " + p.Args[0])
	case p.Args[1] == "status":
		image := func(version string) map[string]any {
			if version == "" {
				return nil
			}
			return map[string]any{"image": map[string]any{"image": "ghcr.io/hale-linux/hale:45"}, "version": version, "imageDigest": "sha256:" + version,
				"timestamp": "2026-12-0" + version[len(version)-1:] + "T10:00:00Z"}
		}
		status := map[string]any{"booted": map[string]any{"image": image("45.1"), "cachedUpdate": image(newer)}}
		if next != "" {
			status["staged"] = map[string]any{"image": image(next)}
		}
		if loaded != "" {
			status["staged"] = map[string]any{"image": image(loaded), "downloadOnly": true}
		}
		out, err := json.Marshal(map[string]any{"status": status})
		return string(out), err
	case slices.Contains(p.Args, "--check"):
		return "", c.wait(ctx, func() chan struct{} { return c.Server })
	case slices.Contains(p.Args, "--from-downloaded"):
		c.did("upgrade " + loaded)
		c.With(func() { c.next, c.loaded = loaded, "" })
		return "", nil
	}
	for lines != nil {
		select {
		case line, more := <-lines:
			if !more {
				lines = nil
				continue
			}
			p.Progress(line)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	c.With(func() {
		if c.Surprise != "" { // the server has something else by now
			c.Newer, c.Surprise = c.Surprise, ""
		}
		c.loaded = c.Newer
	})
	return "", nil
}

// Run implements action.Programs. Only a few programs exist here.
func (c *Computer) Run(ctx context.Context, p action.Program) (string, error) {
	switch p.Args[0] {
	case "/usr/bin/bootc":
		return c.bootc(ctx, p)
	case "/usr/bin/rpm-ostree":
		c.did("drop " + strings.Join(p.Args[1:], " "))
		c.With(func() { c.next, c.loaded = "", "" })
		return "", nil
	case "/usr/bin/btrfs":
		folder := p.Args[len(p.Args)-1]
		if p.Args[2] == "delete" {
			c.did("delete a restore point")
			return "", os.RemoveAll(folder)
		}
		c.did("make a restore point")
		return "", os.MkdirAll(folder, 0o700)
	case "/usr/libexec/hale/hale-widgets":
		return `{"enforces":["confined","host","calendar"]}`, nil
	case "/usr/bin/hale-design":
		return c.design(p)
	case "/usr/bin/ss", "/usr/bin/journalctl":
		return "", nil
	case "/usr/bin/systemctl":
		return "LoadState=not-found\n", nil
	}
	return "", errors.New("there is no " + p.Args[0])
}

// design takes every widget and says how much of it arrived. Showing one prints as
// much as the longest answer may have.
func (c *Computer) design(p action.Program) (string, error) {
	if p.Args[1] != "widget" {
		return "", errors.New("only widgets exist here")
	}
	if p.Args[2] == "show" {
		return `{"ok":true,"source":"` + strings.Repeat("a", 300<<10) + `"}`, nil
	}
	if p.Args[len(p.Args)-1] != "--dry-run" {
		c.did(fmt.Sprintf("%s %s: %d", p.Args[2], p.Args[3], len(p.Input)))
	}
	if strings.Contains(p.Input, "late") && p.Args[len(p.Args)-1] != "--dry-run" {
		return `{"ok":false,"errors":[{"field":"files","text":"too late"}]}`, nil
	}
	return `{"ok":true,"changed":["widgets.saat.source"],"id":"7","new":true,"title":{"tr":"Saat","en":"Clock"}}`, nil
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

// Standing implements engine.Seats.
func (c *Computer) Standing(_ context.Context, uid uint32) (action.Standing, error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	st := action.Standing{Here: !c.Away[uid], Locked: c.Screen[uid], Behind: c.Front != 0 && c.Front != uid}
	if p, err := c.Person(uid); err == nil && c.Front != 0 {
		st.Account = p.Name
	}
	return st, nil
}

// Reveal implements engine.Seats.
func (c *Computer) Reveal(uid uint32) { c.With(func() { c.Screen[uid] = false }) }

// Cover implements engine.Seats.
func (c *Computer) Cover() {
	c.With(func() {
		for uid, shut := range c.Shut {
			c.Screen[uid] = c.Screen[uid] || shut
		}
	})
}

// Admin implements engine.Seats.
func (c *Computer) Admin(uid uint32) bool { return uid != Child }
