package session

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Moods, and the choice between them.
const (
	Night = "night"
	Day   = "day"
	Auto  = "auto"
)

// Looks reads and changes what the desktop looks like. Plasma itself switches
// between night and day by the clock while the person has chosen auto.
type Looks struct {
	// Files are KDE's settings, the strongest first.
	Files []string
	// Names are the look-and-feel packages and colour schemes of the moods.
	Names Names
	// Run starts a program and waits for it.
	Run func(ctx context.Context, name string, args ...string) error
	Now func() time.Time
}

// Names tells which look belongs to which mood.
type Names struct {
	Looks   map[string]string `json:"looks"`
	Schemes map[string]string `json:"schemes"`
}

// ReadNames reads /usr/share/hale/session.json.
func ReadNames(file string) (n Names, err error) {
	raw, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(raw, &n)
	}
	if err == nil && (n.Looks[Night] == "" || n.Looks[Day] == "") {
		err = fmt.Errorf("%s: a look for night and one for day are needed", file)
	}
	return n, err
}

// Settings lists the files KDE's colours can stand in for a person.
func Settings(home string, env func(string) string) []string {
	own := env("XDG_CONFIG_HOME")
	if !filepath.IsAbs(own) {
		own = filepath.Join(home, ".config")
	}
	// The second is where Plasma keeps what a look brings along.
	dirs := []string{own, filepath.Join(own, "kdedefaults")}
	system := env("XDG_CONFIG_DIRS")
	if system == "" {
		system = "/etc/hale/xdg:/usr/share/hale/xdg:/etc/xdg"
	}
	for dir := range strings.SplitSeq(system, ":") {
		if filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		}
	}
	files := make([]string, len(dirs))
	for i, dir := range dirs {
		files[i] = filepath.Join(dir, "kdeglobals")
	}
	return files
}

const (
	keyLook   = "[KDE]LookAndFeelPackage"
	keyAuto   = "[KDE]AutomaticLookAndFeel"
	keyScheme = "[General]ColorScheme"
	keyWindow = "[Colors:Window]BackgroundNormal"
)

// Mood returns what the desktop looks like and what the person chose.
func (l *Looks) Mood() (mood, choice string) {
	found := map[string]string{}
	for _, file := range l.Files {
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		weaker := settings(f, keyLook, keyAuto, keyScheme, keyWindow)
		f.Close()
		maps.Copy(weaker, found)
		found = weaker
	}
	mood = l.moodOf(found)
	if found[keyAuto] == "true" {
		return mood, Auto
	}
	return mood, mood
}

func (l *Looks) moodOf(found map[string]string) string {
	for _, mood := range []string{Night, Day} {
		if s := found[keyScheme]; s != "" && s == l.Names.Schemes[mood] {
			return mood
		}
	}
	// Other colours than ours: dark or light, with the limit that KDE itself
	// uses when a program asks.
	if light, ok := bright(found[keyWindow]); ok {
		if light {
			return Day
		}
		return Night
	}
	for _, mood := range []string{Night, Day} {
		if s := found[keyLook]; s != "" && s == l.Names.Looks[mood] {
			return mood
		}
	}
	if h := l.Now().Hour(); h >= 7 && h < 19 {
		return Day
	}
	return Night
}

func bright(colour string) (light, ok bool) {
	parts := strings.Split(colour, ",")
	if len(parts) < 3 {
		return false, false
	}
	var c [3]int
	for i := range c {
		n, err := strconv.Atoi(strings.TrimSpace(parts[i]))
		if err != nil {
			return false, false
		}
		c[i] = n
	}
	return (c[0]*11+c[1]*16+c[2]*5)/32 >= 192, true
}

// settings picks keys, written "[Group]Key", out of a KDE settings file.
func settings(r io.Reader, keys ...string) map[string]string {
	found := map[string]string{}
	group := ""
	s := bufio.NewScanner(io.LimitReader(r, 4<<20))
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if strings.HasPrefix(line, "[") {
			group = strings.TrimSuffix(line, "[$i]")
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, _, _ = strings.Cut(key, "[") // options such as [$i]
		for _, k := range keys {
			if ok && k == group+strings.TrimSpace(key) {
				found[k] = strings.TrimSpace(value)
			}
		}
	}
	return found
}

// Set changes the choice. A look chosen by hand ends the automatic one; that is
// something Plasma's program does by itself.
func (l *Looks) Set(ctx context.Context, choice string) error {
	switch choice {
	case Auto:
		// Told about it, Plasma changes the look as soon as nobody types or moves
		// the mouse for a moment.
		return l.Run(ctx, "kwriteconfig6", "--notify", "--file", "kdeglobals", "--group", "KDE", "--key", "AutomaticLookAndFeel", "--type", "bool", "true")
	case Night, Day:
		return l.Run(ctx, "plasma-apply-lookandfeel", "--apply", l.Names.Looks[choice])
	}
	return ErrInvalid
}

// Outside runs a program of the desktop as a unit of its own, so that the limits
// of this service do not hold for it, and waits for its end.
func Outside(ctx context.Context, name string, args ...string) error {
	all := append([]string{"--user", "--quiet", "--collect", "--wait", "--slice=background.slice", "--", name}, args...)
	out, err := exec.CommandContext(ctx, "systemd-run", all...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %.300s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}
