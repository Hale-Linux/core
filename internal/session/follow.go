package session

import (
	"context"
	"time"

	"github.com/Hale-Linux/core/internal/watch"
)

// follow calls changed after one of some files has changed and a moment of quiet.
func (l *Live) follow(files []string, changed func()) {
	news := make(chan struct{}, 1)
	for _, file := range files {
		go func() {
			if err := watch.File(l.ctx, file, func() { poke(news) }); l.ctx.Err() == nil {
				l.Log.Error("changes of a file will not be seen", "file", file, "error", err)
			}
		}()
	}
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-news:
		}
		for quiet := false; !quiet; {
			select {
			case <-l.ctx.Done():
				return
			case <-news:
			case <-time.After(l.Pace.Settled):
				quiet = true
			}
		}
		changed()
	}
}

// followSettings notices when the assistant is set up. The closer look starts one
// of its programs, so it waits until the login is over.
func (l *Live) followSettings() {
	first := true
	l.follow(l.Place.Settings, func() {
		l.change(func() { l.configured = l.configured || there(l.Place.Settings[0]) })
		if first {
			first = false
			l.sleep(l.Pace.AfterLogin)
		}
		l.readSettings()
	})
}

func (l *Live) readSettings() {
	configured := there(l.Place.Settings[0])
	if configured && there(l.Place.Setup) {
		ctx, cancel := context.WithTimeout(l.ctx, 15*time.Second)
		defer cancel()
		closer, err := l.Place.Status(ctx)
		if err != nil {
			l.Log.Warn("the assistant does not say whether it is set up", "error", err)
		} else {
			configured = closer
		}
	}
	l.change(func() { l.configured = configured })
}

func (l *Live) followLooks() {
	l.follow(l.Looks.Files[:min(2, len(l.Looks.Files))], l.readMood)
}
