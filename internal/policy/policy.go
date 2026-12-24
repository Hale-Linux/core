// Package policy decides who has to agree to an action. What Hale ships is in
// /usr/share/hale/policy.json; /etc/hale/policy.json changes it on one computer.
package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"syscall"

	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/text"
)

// Tier says how much an action touches.
type Tier string

// The tiers, from harmless to final.
const (
	Read     Tier = "read"     // looks, changes nothing
	Session  Tier = "session"  // apps, sound, display, look, power mode
	System   Tier = "system"   // the computer itself, and can be taken back
	Critical Tier = "critical" // cannot be taken back, or touches something protected
)

func (t Tier) rank() int { return slices.Index([]Tier{Read, Session, System, Critical}, t) }

// Valid reports whether t is one of the tiers.
func (t Tier) Valid() bool { return t.rank() >= 0 }

// Max returns the stricter of two tiers.
func Max(a, b Tier) Tier {
	if a.rank() >= b.rank() {
		return a
	}
	return b
}

// Mode is how much the assistant may do alone.
type Mode string

// The modes, from strict to free.
const (
	Locked     Mode = "locked"
	Hybrid     Mode = "hybrid"
	Autonomous Mode = "autonomous"
)

func (m Mode) rank() int { return slices.Index([]Mode{Locked, Hybrid, Autonomous}, m) }

// Valid reports whether m is one of the modes.
func (m Mode) Valid() bool { return m.rank() >= 0 }

// Raises reports whether changing from m to next gives the assistant more freedom.
func (m Mode) Raises(next Mode) bool { return next.rank() > m.rank() }

// Verdict is the outcome for one action.
type Verdict int

// What can happen to a request.
const (
	Run      Verdict = iota // at once
	Hold                    // the person holds Enter
	Password                // the person types the password
	Refuse                  // never in this mode
)

func (v Verdict) String() string {
	return [...]string{Run: "run", Hold: "hold", Password: "password", Refuse: "refuse"}[v]
}

// Decide is the table of CONTRACTS.md, section 3.2.
func Decide(mode Mode, tier Tier) Verdict {
	switch tier {
	case Read:
		return Run
	case Session:
		if mode == Locked {
			return Hold
		}
		return Run
	case System:
		switch mode {
		case Autonomous:
			return Run
		case Hybrid:
			return Hold
		}
		return Refuse
	case Critical:
		if mode == Hybrid || mode == Autonomous {
			return Password
		}
	}
	return Refuse
}

// Rule protects units from some verbs.
type Rule struct {
	Units    []string `json:"units"`
	Refuse   []string `json:"refuse"`
	Critical []string `json:"critical"`
	Why      text.T   `json:"why"`
}

// File is the content of a policy file.
type File struct {
	Mode     Mode `json:"mode"`
	Approval struct {
		HoldSeconds    int `json:"hold_seconds"`
		ExpiresSeconds int `json:"expires_seconds"`
		MaxWaiting     int `json:"max_waiting"`
	} `json:"approval"`
	// Tiers changes the tier of single actions, as "tool.action": "tier".
	Tiers     map[string]Tier `json:"tiers"`
	Protected []Rule          `json:"protected"`
	Apps      struct {
		Remote string   `json:"remote"`
		Refuse []string `json:"refuse"`
	} `json:"apps"`
	// Updates is "auto" when a new version of the system is downloaded by itself
	// and starts with the next restart, "off" when somebody has to ask for it.
	Updates     string            `json:"updates"`
	Boxes       map[string]string `json:"boxes"`
	BoxPackages map[string]string `json:"box_packages"`
	Snapshots   struct {
		Store string `json:"store"`
		Keep  int    `json:"keep"`
	} `json:"snapshots"`
}

// Policy is the policy in force.
type Policy struct {
	File
	local string // the file that changes are written to

	mu      sync.Mutex
	mode    Mode
	unsaved bool // the file says something else
}

// Load reads the shipped policy and the changes made on this computer. Without a
// readable shipped policy nothing may run. With damaged local changes the policy
// falls back to the strictest mode; problem then says what is wrong.
func Load(shipped, local string) (p *Policy, problem error, err error) {
	p = &Policy{local: local}
	raw, err := os.ReadFile(shipped)
	if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(raw, &p.File); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", shipped, err)
	}
	if err := p.check(); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", shipped, err)
	}
	if problem = p.overlay(local); problem != nil {
		p.File.Mode = Locked
	}
	p.mode = p.File.Mode
	return p, problem, nil
}

func (p *Policy) check() error {
	if !p.File.Mode.Valid() {
		return fmt.Errorf("unknown mode %q", p.File.Mode)
	}
	if p.Updates != "auto" && p.Updates != "off" {
		return fmt.Errorf("unknown choice for updates %q", p.Updates)
	}
	for name, tier := range p.Tiers {
		if !tier.Valid() {
			return fmt.Errorf("%s: unknown tier %q", name, tier)
		}
	}
	for _, r := range p.Protected {
		for _, pattern := range r.Units {
			if _, err := path.Match(pattern, "x"); err != nil || pattern == "" {
				return fmt.Errorf("bad unit pattern %q", pattern)
			}
		}
	}
	a := &p.Approval
	a.HoldSeconds = min(max(a.HoldSeconds, 1), 50)
	a.ExpiresSeconds = min(max(a.ExpiresSeconds, 30), 3600)
	a.MaxWaiting = min(max(a.MaxWaiting, 1), 50)
	p.Snapshots.Keep = min(max(p.Snapshots.Keep, 1), 100)
	return nil
}

// overlay puts the local file over the shipped one. Maps are merged, local rules
// come before shipped ones, everything else is replaced when it is present.
func (p *Policy) overlay(name string) error {
	info, err := os.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && (info.Mode().Perm()&0o022 != 0 || (st.Uid != 0 && int(st.Uid) != os.Geteuid())) {
		return fmt.Errorf("%s can be changed by others than root", name)
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	next := p.File
	next.Tiers = maps.Clone(p.Tiers)
	next.Boxes, next.BoxPackages = maps.Clone(p.Boxes), maps.Clone(p.BoxPackages)
	next.Protected = nil
	if err := json.Unmarshal(raw, &next); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	next.Protected = append(next.Protected, p.Protected...)
	before := p.File
	p.File = next
	if err := p.check(); err != nil {
		p.File = before
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Mode returns the mode in force.
func (p *Policy) Mode() Mode {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mode
}

// SetMode changes the mode and writes it down. The error says that this did not
// work. A stricter mode is in force all the same, see Unsaved; a milder one is not.
func (p *Policy) SetMode(m Mode) error {
	if !m.Valid() {
		return fmt.Errorf("unknown mode %q", m)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.write(m)
	if err != nil && p.mode.Raises(m) {
		return err
	}
	p.mode, p.unsaved = m, err != nil
	return err
}

// Unsaved reports whether the mode in force would be forgotten.
func (p *Policy) Unsaved() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.unsaved
}

// Save tries once more to write down the mode in force.
func (p *Policy) Save() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.unsaved {
		return nil
	}
	err := p.write(p.mode)
	p.unsaved = err != nil
	return err
}

// write puts a mode into the local file. The caller holds the lock.
func (p *Policy) write(m Mode) error {
	// Keep everything else that is in the file, also what this version does not know.
	all := map[string]json.RawMessage{}
	if raw, err := os.ReadFile(p.local); err == nil {
		if json.Unmarshal(raw, &all) != nil || all == nil {
			all = map[string]json.RawMessage{}
		}
	}
	all["mode"], _ = json.Marshal(m)
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.local), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(p.local, append(raw, '\n'), 0o644)
}

// TierOf returns the tier of an action, with the changes made on this computer.
// A change can never make a critical action less than critical.
func (p *Policy) TierOf(tool, action string, usual Tier) Tier {
	if changed, ok := p.Tiers[tool+"."+action]; ok && usual != Critical {
		return changed
	}
	return usual
}

// Protection is what the protected list says about a unit and a verb.
type Protection struct {
	Refused  bool
	Critical bool
	Why      text.T
}

// Protect looks up a unit under all its names and returns the strictest result.
// For every name the first rule that matches counts.
func (p *Policy) Protect(names []string, verb string) Protection {
	var worst Protection
	for _, name := range names {
		for _, r := range p.Protected {
			if !slices.ContainsFunc(r.Units, func(pattern string) bool { ok, _ := path.Match(pattern, name); return ok }) {
				continue
			}
			switch {
			case slices.Contains(r.Refuse, verb):
				return Protection{Refused: true, Critical: true, Why: r.Why}
			case slices.Contains(r.Critical, verb) && !worst.Critical:
				worst = Protection{Critical: true, Why: r.Why}
			}
			break
		}
	}
	return worst
}
