package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/id"
	"github.com/Hale-Linux/core/internal/memo"
	"github.com/Hale-Linux/core/internal/sd"
	"github.com/Hale-Linux/core/internal/watch"
)

// Place is where the assistant lives on this computer, and how to get it going.
type Place struct {
	Address string // the file with its address, there while it answers; its key lies next to it
	Setup   string // the program that sets it up, there when it is installed
	// Settings are the files that are written when it is set up. Without the first
	// one it is not.
	Settings []string
	Verdict  string // the file that remembers what Status said
	// Status looks closely how it is set up.
	Status func(ctx context.Context) (Model, error)
	// Wake starts it and returns when it answers.
	Wake func(ctx context.Context) error
	// Window opens its window with a chat, or as it was left when chat is empty. A
	// window that is open already comes to the front with the help of token.
	Window func(ctx context.Context, chat, token string) error
	// Prepare opens its window where another assistant is installed or signed in.
	Prepare func(ctx context.Context, assistant string) error
}

// Here is the place of the assistant that comes with Hale. bus is the session bus,
// state the folder where this service keeps what it has to remember.
func Here(bus *dbus.Conn, runtime, home, state string) Place {
	const setup = "/usr/lib/memo/setup"
	return Place{
		Address:  filepath.Join(runtime, "memo", "address"),
		Setup:    setup,
		Settings: []string{filepath.Join(home, ".memo", "config", "config.yaml"), filepath.Join(home, ".memo", "data", "providers.json")},
		Verdict:  filepath.Join(state, "memo-status.json"),
		Status: func(ctx context.Context) (Model, error) {
			out, err := exec.CommandContext(ctx, setup, "status").Output()
			if err != nil {
				return Model{}, err
			}
			return readStatus(out, setup+".json")
		},
		Wake: func(ctx context.Context) error { return sd.Job(ctx, bus, "StartUnit", "memo.service") },
		Window: func(ctx context.Context, chat, token string) error {
			if chat == "" {
				return show(ctx, token)
			}
			return show(ctx, token, "--chat="+chat)
		},
		Prepare: func(ctx context.Context, assistant string) error { return show(ctx, "", "--assistant="+assistant) },
	}
}

// show opens the window of the assistant.
func show(ctx context.Context, token string, what ...string) error {
	return open(ctx, "com.memo.memo_flutter", token, append([]string{"memo", "gui"}, what...)...)
}

// open starts a program with a window. app is its desktop file without the ending.
func open(ctx context.Context, app, token string, command ...string) error {
	// In a unit with the name Plasma expects, so that it belongs to the app.
	args := []string{"--user", "--quiet", "--collect", "--slice=app.slice", "--unit=app-" + app + "@" + id.New() + ".service"}
	if token != "" {
		args = append(args, "--setenv=XDG_ACTIVATION_TOKEN="+token)
	}
	args = append(append(args, "--"), command...)
	if out, err := exec.CommandContext(ctx, "systemd-run", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("open the window: %w: %.200s", err, out)
	}
	return nil
}

func there(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

// errAsleep means that the assistant could not be started, or did not answer in time.
var errAsleep = errors.New("the assistant could not be started")

// patience is how long starting the assistant may take: a slow disk needs a while.
const patience = 45 * time.Second

// link is the connection to the assistant. It is there while the assistant
// answers, and costs nothing while nothing happens.
type link struct {
	place Place
	log   *slog.Logger
	heard func(memo.Activity) // what the assistant does
	moved func()              // it came or went
	again chan struct{}       // look at the address once more
	waits []time.Duration     // between tries while an address does not answer

	mu     sync.Mutex
	client *memo.Client
	news   chan struct{} // closed when client changes
}

func newLink(place Place, log *slog.Logger, heard func(memo.Activity), moved func()) *link {
	return &link{place: place, log: log, heard: heard, moved: moved, again: make(chan struct{}, 1), news: make(chan struct{}),
		waits: []time.Duration{300 * time.Millisecond, time.Second, 4 * time.Second, 15 * time.Second}}
}

func poke(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// now returns the assistant, or nil while it does not answer.
func (k *link) now() *memo.Client {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.client
}

func (k *link) set(c *memo.Client) {
	k.mu.Lock()
	same := k.client == c
	if !same {
		k.client = c
		close(k.news)
		k.news = make(chan struct{})
	}
	k.mu.Unlock()
	if !same {
		k.moved()
	}
}

// run follows the assistant through its comings and goings until ctx ends.
func (k *link) run(ctx context.Context) {
	go func() {
		if err := watch.File(ctx, k.place.Address, func() { poke(k.again) }); ctx.Err() == nil {
			k.log.Error("cannot see when the assistant starts", "error", err)
		}
	}()
	for tries := 0; ctx.Err() == nil; {
		address, err := memo.Address(k.place.Address)
		if err == nil {
			c := memo.New(address, memo.KeyFile(k.place.Address))
			err = c.Follow(ctx, func(a memo.Activity) {
				tries = 0
				k.set(c)
				k.heard(a)
			})
			k.set(nil)
		}
		// The file is gone: it will be seen when it comes back. An address that
		// does not answer is tried a few times.
		var later <-chan time.Time
		if !errors.Is(err, os.ErrNotExist) && tries < len(k.waits) {
			later = time.After(k.waits[tries])
			tries++
		} else if !errors.Is(err, os.ErrNotExist) && ctx.Err() == nil {
			k.log.Warn("the assistant has an address but does not answer", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-later:
		case <-k.again:
			tries = 0
		}
	}
}

// reach returns the assistant and starts it when it is not running.
func (k *link) reach(ctx context.Context) (*memo.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	for woken := false; ; {
		k.mu.Lock()
		c, news := k.client, k.news
		k.mu.Unlock()
		if c != nil {
			return c, nil
		}
		if !woken {
			woken = true
			if err := k.place.Wake(ctx); err != nil {
				return nil, fmt.Errorf("%w: %w", errAsleep, err)
			}
			poke(k.again)
			continue
		}
		select {
		case <-news:
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: it does not answer", errAsleep)
		}
	}
}
