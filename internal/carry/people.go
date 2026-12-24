package carry

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The files with the accounts and how many fields a line of them has.
var tables = map[string]int{"passwd": 7, "shadow": 9, "group": 4, "gshadow": 4, "subuid": 3, "subgid": 3}

// needed are the tables without which there is no computer to log in to.
var needed = []string{"passwd", "shadow", "group"}

// table is one such file: its lines, split into fields.
type table [][]string

// accounts are the accounts of one version of the system.
type accounts struct {
	tables map[string]table
	// What the version brings itself, in /usr/lib: names and their numbers.
	users, groups map[string]string
}

const (
	admins   = "wheel"
	firstUID = 1000
	nobody   = 65534
)

var goodName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}\$?$`)

// parse reads a table. Empty lines have no meaning and go. Anything else that is
// not as it should be is an error: whoever writes accounts must not guess.
func parse(file string, raw []byte) (table, error) {
	var t table
	seen := map[string]bool{}
	for n, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, ":")
		switch {
		case len(f) != tables[file]:
			return nil, fmt.Errorf("%s, line %d: %d fields instead of %d", file, n+1, len(f), tables[file])
		case !goodName.MatchString(f[0]) || strings.ContainsAny(line, "\x00\r"):
			return nil, fmt.Errorf("%s, line %d: not a usable entry", file, n+1)
		case seen[f[0]] && tables[file] != 3: // a person may have several ranges for containers
			return nil, fmt.Errorf("%s: %s is there twice", file, f[0])
		}
		if at := map[string][]int{"passwd": {2, 3}, "group": {2}, "subuid": {1, 2}, "subgid": {1, 2}}[file]; at != nil {
			for _, i := range at {
				if v, err := strconv.ParseUint(f[i], 10, 32); err != nil || strconv.FormatUint(v, 10) != f[i] {
					return nil, fmt.Errorf("%s: %s has %q for a number", file, f[0], f[i])
				}
			}
		}
		seen[f[0]] = true
		t = append(t, f)
	}
	return t, nil
}

func (t table) bytes() []byte {
	var b strings.Builder
	for _, f := range t {
		b.WriteString(strings.Join(f, ":") + "\n")
	}
	return []byte(b.String())
}

func (t table) find(name string) []string {
	if i := slices.IndexFunc(t, func(f []string) bool { return f[0] == name }); i >= 0 {
		return t[i]
	}
	return nil
}

// personal reports whether a number belongs to people: root and everybody from
// 1000 on. All others belong to the version of the system.
func personal(id string) bool { return id == "0" || shared(id) }

// shared is the same for groups: the group of root belongs to the system.
func shared(id string) bool {
	n, err := strconv.ParseUint(id, 10, 32)
	return err == nil && n >= firstUID && n != nobody
}

// people returns the names of the people and their numbers.
func (a *accounts) people() map[string]string {
	all := map[string]string{}
	for _, f := range a.tables["passwd"] {
		if personal(f[2]) {
			all[f[0]] = f[2]
		}
	}
	return all
}

// check makes sure that the people of the running version can be taken over as
// they are.
func (a *accounts) check() error {
	owner := map[string]string{}
	for _, f := range a.tables["passwd"] {
		if !personal(f[2]) {
			continue
		}
		if other := owner[f[2]]; other != "" {
			return fmt.Errorf("passwd: %s and %s have the same number", other, f[0])
		}
		owner[f[2]] = f[0]
		if f[1] != "x" {
			return fmt.Errorf("passwd: the password of %s is not in shadow", f[0])
		}
		if a.tables["shadow"].find(f[0]) == nil {
			return fmt.Errorf("shadow: %s is missing", f[0])
		}
	}
	if owner["0"] != "root" {
		return fmt.Errorf("passwd: root is missing")
	}
	groups := map[string]string{}
	for _, f := range a.tables["group"] {
		if other := groups[f[2]]; other != "" && shared(f[2]) {
			return fmt.Errorf("group: %s and %s have the same number", other, f[0])
		}
		groups[f[2]] = f[0]
	}
	return nil
}

// merge returns the accounts of an older version with the people of now: they
// come with their passwords, groups and ranges for containers, and whoever does
// not exist any more goes. The accounts of the older system itself stay.
func merge(now, old *accounts) (*accounts, error) {
	if err := now.check(); err != nil {
		return nil, fmt.Errorf("now: %w", err)
	}
	people, were := now.people(), old.people()
	if len(people) == 1 && len(were) > 1 {
		return nil, fmt.Errorf("now: there is nobody but root")
	}
	for name, id := range people {
		own, brought := old.users[name]
		if f := old.tables["passwd"].find(name); f != nil && !personal(f[2]) || brought && own != id {
			return nil, fmt.Errorf("%s is an account of the older system", name)
		}
	}
	next := &accounts{tables: map[string]table{}, users: old.users, groups: old.groups}
	for _, file := range []string{"passwd", "shadow"} {
		root := now.tables[file].find("root")
		system := choose(old.tables[file], func(name string) bool { return people[name] == "" && were[name] == "" })
		next.tables[file] = slices.Concat(table{root}, system, choose(now.tables[file], func(name string) bool { return name != "root" && people[name] != "" }))
	}
	if err := mergeGroups(now, old, next, people, were); err != nil {
		return nil, err
	}
	for _, file := range []string{"subuid", "subgid"} {
		next.tables[file] = slices.Concat(choose(old.tables[file], func(name string) bool { return !among(people, name) && !among(were, name) }),
			choose(now.tables[file], func(name string) bool { return among(people, name) }))
	}
	return next, next.sound(now, people)
}

// among reports whether somebody is one of the people. The files with the ranges
// for containers may have numbers instead of names.
func among(people map[string]string, who string) bool {
	return people[who] != "" || slices.Contains(numbers(people), who)
}

func numbers(m map[string]string) []string {
	var all []string
	for _, v := range m {
		all = append(all, v)
	}
	return all
}

func choose(t table, want func(name string) bool) table {
	var some table
	for _, f := range t {
		if want(f[0]) {
			some = append(some, f)
		}
	}
	return some
}

func members(field string) []string {
	return strings.FieldsFunc(field, func(r rune) bool { return r == ',' })
}

// mergeGroups fills in group and gshadow.
func mergeGroups(now, old, next *accounts, people, were map[string]string) error {
	exists := func(name string) bool { return people[name] != "" }
	mine := map[string]bool{} // groups of people, in both versions
	for _, a := range []*accounts{now, old} {
		for _, f := range a.tables["group"] {
			mine[f[0]] = mine[f[0]] || shared(f[2])
		}
	}
	for _, f := range old.tables["group"] {
		if shared(f[2]) {
			continue
		}
		if mine[f[0]] {
			return fmt.Errorf("%s is a group of the older system", f[0])
		}
		// Who belongs to it is a matter of now, as far as people are concerned. A
		// group that is unknown now keeps the people who still exist.
		here := now.tables["group"].find(f[0])
		_, brought := now.groups[f[0]]
		list := slices.DeleteFunc(members(f[3]), func(name string) bool {
			return exists(name) && (here != nil || brought) || !exists(name) && were[name] != ""
		})
		if here != nil {
			list = append(list, slices.DeleteFunc(members(here[3]), func(name string) bool { return !exists(name) })...)
		}
		next.tables["group"] = append(next.tables["group"], []string{f[0], f[1], f[2], strings.Join(list, ",")})
	}
	for _, f := range now.tables["group"] {
		if shared(f[2]) {
			if _, taken := old.groups[f[0]]; taken {
				return fmt.Errorf("%s is a group of the older system", f[0])
			}
			next.tables["group"] = append(next.tables["group"], f)
			continue
		}
		list := slices.DeleteFunc(members(f[3]), func(name string) bool { return !exists(name) })
		if id, brought := old.groups[f[0]]; brought && len(list) > 0 && next.tables["group"].find(f[0]) == nil {
			next.tables["group"] = append(next.tables["group"], []string{f[0], "x", id, strings.Join(list, ",")})
		}
	}

	// gshadow says the same once more, and who may manage a group.
	if len(old.tables["gshadow"]) == 0 {
		return nil
	}
	for _, f := range old.tables["gshadow"] {
		if !mine[f[0]] {
			next.tables["gshadow"] = append(next.tables["gshadow"], f)
		}
	}
	for _, g := range next.tables["group"] {
		from := old.tables["gshadow"].find(g[0])
		if mine[g[0]] {
			from = now.tables["gshadow"].find(g[0])
		}
		if from == nil {
			from = []string{g[0], "!", "", ""}
		}
		if next.tables["gshadow"].find(g[0]) == nil && (mine[g[0]] || g[3] != "") {
			next.tables["gshadow"] = append(next.tables["gshadow"], from)
		}
	}
	for i, f := range next.tables["gshadow"] {
		left := func(field string) string {
			return strings.Join(slices.DeleteFunc(members(field), func(name string) bool { return were[name] != "" && !exists(name) }), ",")
		}
		list := left(f[3])
		if g := next.tables["group"].find(f[0]); g != nil {
			list = g[3]
		}
		next.tables["gshadow"][i] = []string{f[0], f[1], left(f[2]), list}
	}
	return nil
}

// sound looks at the result once more, as if somebody else had made it: nobody
// may be locked out, nobody may come back, nobody may lose or gain power.
func (a *accounts) sound(now *accounts, people map[string]string) error {
	for file, t := range a.tables {
		if again, err := parse(file, t.bytes()); err != nil || len(again) != len(t) {
			return fmt.Errorf("the result: %s: %w", file, err)
		}
	}
	if err := a.check(); err != nil {
		return fmt.Errorf("the result: %w", err)
	}
	if got := a.people(); len(got) != len(people) {
		return fmt.Errorf("the result has %d people instead of %d", len(got), len(people))
	}
	for name := range people {
		for _, file := range []string{"passwd", "shadow"} {
			if !slices.Equal(a.tables[file].find(name), now.tables[file].find(name)) {
				return fmt.Errorf("the result: %s is not as it is now in %s", name, file)
			}
		}
		gid := a.tables["passwd"].find(name)[3]
		if !slices.ContainsFunc(a.tables["group"], func(g []string) bool { return g[2] == gid }) && !slices.Contains(numbers(a.groups), gid) {
			return fmt.Errorf("the group %s of %s does not exist in the older system", gid, name)
		}
	}
	power := func(a *accounts) []string {
		var list []string
		if g := a.tables["group"].find(admins); g != nil {
			list = slices.DeleteFunc(members(g[3]), func(name string) bool { return people[name] == "" })
		}
		slices.Sort(list)
		return list
	}
	if had, has := power(now), power(a); !slices.Equal(had, has) {
		return fmt.Errorf("the result: administrators would be %v instead of %v", has, had)
	}
	return nil
}
