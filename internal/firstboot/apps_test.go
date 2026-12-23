package firstboot

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func later(t *testing.T, content string, install func(string) error) (*Later, *strings.Builder) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "apps.json")
	if content != "" {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	log := &strings.Builder{}
	return &Later{File: file, Log: slog.New(slog.NewTextHandler(log, nil)), Online: func(ctx context.Context) error { return ctx.Err() },
		Install: func(_ context.Context, app string) error { return install(app) }, Pauses: []time.Duration{0, 0}}, log
}

func TestLater(t *testing.T) {
	var tried []string
	l, log := later(t, `{"apps":["a.b.C","d.e.F","g.h.I"]}`, func(app string) error {
		tried = append(tried, app)
		switch {
		case app == "d.e.F" && len(tried) < 5: // works the second time
			return errors.New("no route")
		case app == "g.h.I":
			return ErrNever
		}
		return nil
	})
	if err := l.Do(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a.b.C", "d.e.F", "g.h.I", "d.e.F", "d.e.F"}; !slices.Equal(tried, want) {
		t.Errorf("tried %q, want %q", tried, want)
	}
	if exists(l.File) {
		t.Error("the list is still there")
	}
	if !strings.Contains(log.String(), "no route") {
		t.Errorf("log: %s", log)
	}
}

func TestLaterGivesUp(t *testing.T) {
	n := 0
	l, _ := later(t, `{"apps":["gone.from.Shop"]}`, func(string) error { n++; return errors.New("not found") })
	for range 6 { // starts of the computer
		if err := l.Do(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if n != enough || exists(l.File) {
		t.Errorf("%d attempts, list there: %v", n, exists(l.File))
	}
}

func TestLaterStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	l, _ := later(t, `{"apps":["a.b.C","d.e.F"]}`, func(app string) error {
		if app == "d.e.F" {
			cancel()
			return errors.New("interrupted")
		}
		return nil
	})
	if err := l.Do(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	raw, err := os.ReadFile(l.File)
	if err != nil || string(raw) != `{"apps":["d.e.F"]}`+"\n" {
		t.Errorf("%s, %v", raw, err)
	}
	for _, content := range []string{"", "{"} { // nothing to do, nothing to read
		l, _ := later(t, content, func(string) error { t.Error("installed something"); return nil })
		if err := l.Do(t.Context()); (err == nil) != (content == "") || exists(l.File) {
			t.Errorf("%q: %v, list there: %v", content, err, exists(l.File))
		}
	}
}
