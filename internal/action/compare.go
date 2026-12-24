package action

import (
	"path/filepath"
	"regexp"
	"strings"
)

// changes is what is different between two restore points.
type changes struct {
	Added   []string `json:"added"`
	Changed []string `json:"changed"`
	Deleted []string `json:"deleted"`
	Moved   []string `json:"moved"`
	More    int      `json:"not_shown,omitempty"`
	Caches  int      `json:"in_caches,omitempty"` // apps make these files again when they need them
}

// mostNames is how many names there are of each kind.
const mostNames = 100

// names are those of one kind. What people see in their folders comes first, then
// what apps keep in hidden ones.
type names struct{ own, hidden []string }

func (n names) first() []string {
	all := append(append([]string{}, n.own...), n.hidden...)
	return all[:min(mostNames, len(all))]
}

// comparison understands the text of "btrfs receive --dump": one change per line,
// new files first under a temporary name. It remembers no more than it shows.
type comparison struct {
	added, changed, deleted, moved names
	seen                           map[string]bool
	last                           string
	all, caches                    int
}

func (c *comparison) changes() changes {
	out := changes{Added: c.added.first(), Changed: c.changed.first(), Deleted: c.deleted.first(), Moved: c.moved.first(), Caches: c.caches}
	out.More = c.all - len(out.Added) - len(out.Changed) - len(out.Deleted) - len(out.Moved)
	return out
}

// add takes a name into a list. Several changes of one file follow each other.
func (c *comparison) add(list *names, name, shown string) {
	if name == "" || name == c.last || c.seen[name] {
		return
	}
	c.last = name
	if name == ".cache" || strings.HasPrefix(name, ".cache/") {
		c.caches++
		return
	}
	c.all++
	place := &list.own
	if strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
		place = &list.hidden
	}
	if len(*place) < mostNames {
		*place = append(*place, shown)
		if c.seen == nil {
			c.seen = map[string]bool{}
		}
		c.seen[name] = true
	}
}

var orphan = regexp.MustCompile(`^o\d+-\d+-\d+$`)

// read takes one line.
func (c *comparison) read(line string) {
	op, rest, ok := strings.Cut(strings.TrimRight(line, "\n"), " ")
	if !ok {
		return
	}
	from, args := dumpPath(strings.TrimLeft(rest, " "))
	temporary := orphan.MatchString(filepath.Base(from))
	switch op {
	case "rename":
		to, _ := dumpPath(strings.TrimPrefix(args, "dest="))
		switch {
		case temporary:
			c.add(&c.added, to, to)
		case orphan.MatchString(filepath.Base(to)):
			c.add(&c.deleted, from, from)
		default:
			c.add(&c.moved, to, from+" → "+to)
		}
	case "unlink", "rmdir":
		if !temporary {
			c.add(&c.deleted, from, from)
		}
	case "write", "update_extent", "clone", "truncate":
		if !temporary {
			c.add(&c.changed, from, from)
		}
	}
}

// dumpPath takes the path from the start of s. The first part of it is the name
// of the restore point; blanks inside a path are written with a backslash.
func dumpPath(s string) (name, rest string) {
	var b strings.Builder
	i := 0
	for ; i < len(s) && s[i] != ' '; i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	_, name, _ = strings.Cut(strings.TrimPrefix(b.String(), "./"), "/")
	return name, strings.TrimLeft(s[i:], " ")
}
