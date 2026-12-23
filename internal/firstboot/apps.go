package firstboot

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/atomicfile"
)

type list struct {
	Apps []string `json:"apps"`
	// Failed counts attempts, also over several starts: an application that is
	// gone from the shop must not be asked for until the end of days.
	Failed map[string]int `json:"failed,omitempty"`
}

const enough = 12

// ErrNever is returned by Later.Install for an application that will never be
// installed here.
var ErrNever = errors.New("not allowed on this computer")

// Later installs applications in the background that the installer could not get.
type Later struct {
	File    string
	Log     *slog.Logger
	Online  func(ctx context.Context) error // waits for the internet
	Install func(ctx context.Context, app string) error
	Pauses  []time.Duration // between the rounds; after the last one the next start goes on
}

// Do installs what is on the list and takes it off, one by one.
func (l *Later) Do(ctx context.Context) error {
	var todo list
	raw, err := os.ReadFile(l.File)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &todo); err != nil {
		return errors.Join(err, atomicfile.Remove(l.File))
	}
	for round := 0; ; round++ {
		if err := l.Online(ctx); err != nil {
			return err
		}
		for _, app := range slices.Clone(todo.Apps) {
			err := l.Install(ctx, app)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil && !errors.Is(err, ErrNever) && todo.Failed[app]+1 < enough {
				l.Log.Warn("an application is not installed yet", "app", app, "error", err)
				if todo.Failed == nil {
					todo.Failed = map[string]int{}
				}
				todo.Failed[app]++
			} else {
				l.Log.Info("done with an application", "app", app, "error", err)
				todo.Apps = slices.DeleteFunc(todo.Apps, func(a string) bool { return a == app })
				delete(todo.Failed, app)
			}
			if err := l.keep(todo); err != nil {
				return err
			}
		}
		if len(todo.Apps) == 0 {
			return atomicfile.Remove(l.File)
		}
		if round >= len(l.Pauses) {
			l.Log.Warn("some applications are left for the next start", "apps", strings.Join(todo.Apps, " "))
			return nil
		}
		select {
		case <-time.After(l.Pauses[round]):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (l *Later) keep(todo list) error {
	raw, err := json.Marshal(todo)
	if err != nil {
		return err
	}
	return atomicfile.Write(l.File, append(raw, '\n'), 0o600)
}
