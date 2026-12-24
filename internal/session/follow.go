package session

import (
	"encoding/json"
	"io"
	"os"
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

// maxLook is far more than a look needs.
const maxLook = 64 << 10

// readLook returns the look that the person made. A file that is not there, too
// large or broken counts as none: the desktop then looks as it came.
func readLook(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxLook+1))
	var object map[string]json.RawMessage
	if err != nil || len(raw) > maxLook || json.Unmarshal(raw, &object) != nil || object == nil {
		return ""
	}
	return busText(string(raw))
}

func (l *Live) followDesign() {
	l.follow([]string{l.Design}, func() {
		look := readLook(l.Design)
		l.change(func() { l.look = look })
	})
}
