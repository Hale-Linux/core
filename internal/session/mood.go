package session

import (
	"context"
	"errors"
	"time"

	"github.com/Hale-Linux/core/internal/system"
)

// followMood tells haled how the desktop looks, for the screens before it: whoever
// has a bright desktop shall not go through a dark one. It tells every change once.
func (l *Live) followMood() {
	told := ""
	poke(l.dress)
	l.announce(l.dress, l.Pace.Settled, func() {
		for wait := l.Pace.News; ; wait *= 4 {
			l.mu.Lock()
			choice := l.choice // auto, or the mood that is there
			l.mu.Unlock()
			if choice == told {
				return
			}
			ctx, cancel := context.WithTimeout(l.ctx, busLimit)
			err := l.System.SetMood(ctx, choice)
			cancel()
			if l.ctx.Err() != nil {
				return
			}
			if err != nil {
				l.Log.Warn("the login screen does not know how the desktop looks", "error", err)
			}
			if err == nil || errors.Is(err, system.ErrAway) || errors.Is(err, system.ErrInvalid) {
				told = choice // a no stays a no until the look changes
				return
			}
			if wait > 100*l.Pace.News {
				return
			}
			l.sleep(min(wait, time.Hour))
		}
	})
}
