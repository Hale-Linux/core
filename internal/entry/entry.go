// Package entry reads desktop entries, the files that tell what people call a
// program.
package entry

import (
	"strings"

	"github.com/Hale-Linux/core/internal/text"
)

// Entry is what matters about one.
type Entry struct {
	Name   text.T
	Exec   string
	Hidden bool // not in the menu
}

// Parse reads the content of a .desktop file.
func Parse(content string) Entry {
	var e Entry
	main := false
	for line := range strings.Lines(content) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			main = line == "[Desktop Entry]"
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !main || !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "Name":
			e.Name.EN = text.Clean(value, 40)
		case "Name[tr]":
			e.Name.TR = text.Clean(value, 40)
		case "Exec":
			e.Exec = value
		case "NoDisplay", "Hidden":
			e.Hidden = e.Hidden || value == "true"
		}
	}
	if e.Name.TR == "" {
		e.Name.TR = e.Name.EN
	}
	return e
}

// Program is the program that the entry starts and nothing but that: an entry that
// gives it something to do, such as a page of the settings or a script, names that
// and not the program.
func (e Entry) Program() string {
	words := strings.Fields(e.Exec)
	if len(words) == 0 {
		return ""
	}
	for _, w := range words[1:] {
		if !strings.HasPrefix(w, "%") && !strings.HasPrefix(w, "-") {
			return ""
		}
	}
	return strings.Trim(words[0], `"`)
}
