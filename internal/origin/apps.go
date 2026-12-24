package origin

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Hale-Linux/core/internal/entry"
	"github.com/Hale-Linux/core/internal/text"
)

// menu has the desktop entries that came with the system. Those of flatpaks and of
// the person are elsewhere, and what they say is not verified by anybody.
const menu = "/usr/share/applications"

// apps knows what people call the programs of the system.
type apps struct {
	mu    sync.Mutex
	at    time.Time
	names map[string]text.T // by path; nil when nobody has looked yet
}

// name returns what people call a program below /usr, if it has a desktop entry.
func (a *apps) name(root, program string) text.T {
	a.mu.Lock()
	defer a.mu.Unlock()
	info, err := os.Stat(root + menu)
	if err != nil {
		return text.T{}
	}
	if a.names == nil || !info.ModTime().Equal(a.at) {
		a.names, a.at = read(root), info.ModTime()
	}
	return a.names[program]
}

func read(root string) map[string]text.T {
	names := map[string]text.T{}
	shown := map[string]bool{}
	files, _ := filepath.Glob(root + menu + "/*.desktop") // in the order of their names
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		e := entry.Parse(string(raw))
		program := find(root, e.Program())
		if program == "" || e.Name.Empty() || shown[program] || e.Hidden && !names[program].Empty() {
			continue
		}
		names[program], shown[program] = e.Name, !e.Hidden
	}
	return names
}

// find returns the file of a program that an entry names, if it came with the system.
func find(root, program string) string {
	where := []string{program}
	if !strings.Contains(program, "/") {
		where = []string{path.Join("/usr/bin", program), path.Join("/usr/sbin", program)}
	}
	for _, name := range where {
		if program == "" || !path.IsAbs(name) {
			continue
		}
		if file, err := filepath.EvalSymlinks(root + name); err == nil {
			if file = strings.TrimPrefix(file, root); strings.HasPrefix(file, "/usr/") {
				return file
			}
		}
	}
	return ""
}
