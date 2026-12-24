package session

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/atomicfile"
	"github.com/Hale-Linux/core/internal/text"
)

// Model is what the assistant thinks with, if it is set up at all.
type Model struct {
	Configured bool   `json:"configured"`
	Kind       string `json:"kind,omitempty"` // local, key, free
	Name       string `json:"name,omitempty"` // as a person knows it
}

// readStatus reads what `setup status` prints. catalogue is the file of the
// assistant that knows what the companies call themselves; it may be missing.
func readStatus(status []byte, catalogue string) (Model, error) {
	var said struct {
		Configured *bool  `json:"configured"`
		Mode       string `json:"mode"`
		Provider   string `json:"provider"`
		Model      string `json:"model"`
	}
	if err := json.Unmarshal(status, &said); err != nil || said.Configured == nil {
		return Model{}, fmt.Errorf("the status of the assistant is %.100q", status)
	}
	m := Model{Configured: *said.Configured}
	if !m.Configured {
		return m, nil
	}
	switch said.Mode {
	case "local":
		m.Name = strings.TrimSuffix(said.Model, ".gguf")
	case "free": // the model behind it changes all the time
		m.Name = cmp.Or(company(catalogue, said.Provider), said.Provider)
	case "key":
		m.Name = cmp.Or(company(catalogue, said.Provider), said.Provider)
		if said.Model != "" {
			m.Name = strings.TrimPrefix(m.Name+", "+said.Model, ", ")
		}
	default:
		return m, nil
	}
	m.Kind, m.Name = said.Mode, text.Clean(m.Name, 100)
	return m, nil
}

// company returns how the company behind an identifier is called.
func company(catalogue, id string) string {
	type entry struct {
		ID       string `json:"id"`
		Provider string `json:"provider"`
		Name     string `json:"name"`
	}
	var known struct {
		Free      entry   `json:"free"`
		Providers []entry `json:"providers"`
	}
	raw, err := os.ReadFile(catalogue)
	if err != nil || json.Unmarshal(raw, &known) != nil {
		return ""
	}
	for _, e := range append(known.Providers, known.Free) {
		if id != "" && (e.ID == id || e.Provider == id) {
			return e.Name
		}
	}
	return ""
}

// verdict is what the assistant said about its settings, and about which ones.
// It is kept, because asking starts one of its programs and the settings rarely
// change.
type verdict struct {
	About string `json:"about"`
	Model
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
func (p Place) known() (m Model, sure bool) {
	about := p.about()
	if about == "" {
		return Model{}, true
	}
	var v verdict
	raw, err := os.ReadFile(p.Verdict)
	if err != nil || json.Unmarshal(raw, &v) != nil || v.About != about {
		return Model{Configured: true}, false // there are settings, so probably
	}
	return v.Model, true
}

// followSettings notices when the assistant is set up.
func (l *Live) followSettings() {
	first := true
	l.follow(l.Place.Settings, func() {
		model, sure := l.Place.known()
		if !sure {
			if first {
				l.sleep(l.Pace.AfterLogin)
			}
			model = l.askSettings(model)
		}
		first = false
		l.change(func() { l.model = model })
	})
}

// askSettings lets the assistant say how it is set up. guess is for when it does
// not.
func (l *Live) askSettings(guess Model) Model {
	about := l.Place.about()
	if about == "" || !there(l.Place.Setup) {
		return Model{Configured: about != ""}
	}
	ctx, cancel := context.WithTimeout(l.ctx, 15*time.Second)
	defer cancel()
	model, err := l.Place.Status(ctx)
	if err != nil {
		l.Log.Warn("the assistant does not say how it is set up", "error", err)
		return guess
	}
	raw, err := json.Marshal(verdict{About: about, Model: model})
	if err == nil {
		err = os.MkdirAll(filepath.Dir(l.Place.Verdict), 0o700)
	}
	if err == nil {
		err = atomicfile.Write(l.Place.Verdict, raw, 0o600)
	}
	if err != nil {
		l.Log.Warn("it will be asked again after the next login", "error", err)
	}
	return model
}
