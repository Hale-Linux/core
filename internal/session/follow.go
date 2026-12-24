package session

import (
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

func (l *Live) followLooks() {
	l.follow(l.Looks.Files[:min(2, len(l.Looks.Files))], l.readMood)
}
