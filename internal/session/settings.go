package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/atomicfile"
)

// verdict is what the assistant said about its settings, and about which ones.
// It is kept, because asking starts one of its programs and the settings rarely
// change.
type verdict struct {
	About      string `json:"about"`
	Configured bool   `json:"configured"`
}

// about tells one state of the settings from every other. It is empty when there
// are none: then the assistant is not set up.
func (p Place) about() string {
	if !there(p.Settings[0]) {
		return ""
	}
	var all []string
	for _, file := range p.Settings {
		if info, err := os.Stat(file); err == nil {
			all = append(all, fmt.Sprintf("%s %d %d", filepath.Base(file), info.Size(), info.ModTime().UnixNano()))
		}
	}
	return strings.Join(all, ", ")
}

// known returns what is known without asking.
func (p Place) known() (configured, sure bool) {
	about := p.about()
	if about == "" {
		return false, true
	}
	var v verdict
	raw, err := os.ReadFile(p.Verdict)
	if err != nil || json.Unmarshal(raw, &v) != nil || v.About != about {
		return true, false // there are settings, so probably
	}
	return v.Configured, true
}

// followSettings notices when the assistant is set up.
func (l *Live) followSettings() {
	first := true
	l.follow(l.Place.Settings, func() {
		configured, sure := l.Place.known()
		if !sure {
			if first {
				l.sleep(l.Pace.AfterLogin)
			}
			configured = l.askSettings(configured)
		}
		first = false
		l.change(func() { l.configured = configured })
	})
}

// askSettings lets the assistant say whether it is set up. guess is for when it
// does not.
func (l *Live) askSettings(guess bool) bool {
	about := l.Place.about()
	if about == "" || !there(l.Place.Setup) {
		return about != ""
	}
	ctx, cancel := context.WithTimeout(l.ctx, 15*time.Second)
	defer cancel()
	configured, err := l.Place.Status(ctx)
	if err != nil {
		l.Log.Warn("the assistant does not say whether it is set up", "error", err)
		return guess
	}
	raw, err := json.Marshal(verdict{About: about, Configured: configured})
	if err == nil {
		err = os.MkdirAll(filepath.Dir(l.Place.Verdict), 0o700)
	}
	if err == nil {
		err = atomicfile.Write(l.Place.Verdict, raw, 0o600)
	}
	if err != nil {
		l.Log.Warn("it will be asked again after the next login", "error", err)
	}
	return configured
}
