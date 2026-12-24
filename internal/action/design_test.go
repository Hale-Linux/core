package action

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
)

// broken is a hale-design that falls over.
func broken([]string) (string, error) { return "half {", &ExitError{Code: 101, Text: "panic"} }

// design is hale-design as the contract has it, with the ids 1, 2, 3 ... for its
// changes. Changing the height of the strip to 4 is what it does not allow.
func (f *fake) design(a []string) (string, error) {
	f.mu.Lock()
	input := f.ran[len(f.ran)-1].Input
	f.mu.Unlock()
	now := map[string]json.RawMessage{}
	if n := len(f.designs); n > 0 {
		_ = json.Unmarshal([]byte(f.designs[n-1]), &now)
	}
	keep := func(names []string) (string, error) {
		raw, _ := json.Marshal(now)
		f.designs = append(f.designs, string(raw))
		slices.Sort(names)
		list, _ := json.Marshal(names)
		there := []string{}
		for field := range now {
			if name, ok := strings.CutPrefix(field, "widgets."); ok {
				there = append(there, name)
			}
		}
		widgets, _ := json.Marshal(there)
		return fmt.Sprintf(`{"ok":true,"widgets":%s,"changed":%s,"notes":[{"tr":"Yazı okunsun diye renk biraz açıldı.","en":"The colour is a little lighter, so that the text can be read."}],"id":"%d"}`+"\n", widgets, list, len(f.designs)), nil
	}
	switch a[0] {
	case "show":
		return `{"choices":{}}`, nil
	case "widget":
		return f.widget(a[1:], input, now, keep)
	case "palette":
		return fmt.Sprintf(`{"file":%q,"colors":[]}`, a[1]), nil
	case "apply":
		var part map[string]json.RawMessage
		if err := json.Unmarshal([]byte(input), &part); err != nil {
			return "", &ExitError{Code: 2, Text: err.Error()}
		}
		if strings.Contains(input, `"height":4}`) {
			return `{"ok":false,"errors":[{"field":"strip.height","text":"at least 40","alternative":"40 is quieter"}]}`, &ExitError{Code: 1}
		}
		var names []string
		for name, v := range part {
			if string(now[name]) != string(v) {
				names = append(names, name+".x")
			}
		}
		if slices.Contains(a, "--dry-run") {
			slices.Sort(names)
			list, _ := json.Marshal(names)
			return fmt.Sprintf(`{"ok":true,"changed":%s,"notes":[]}`, strings.Replace(string(list), "null", "[]", 1)), nil
		}
		maps.Copy(now, part)
		return keep(names)
	case "undo":
		if len(a) == 1 {
			a = append(a, fmt.Sprint(len(f.designs)))
		}
		var n int
		if _, err := fmt.Sscan(a[1], &n); err != nil || n < 1 || n > len(f.designs) {
			return `{"ok":false,"errors":[{"field":"id","text":"there is no such change"}]}`, &ExitError{Code: 1}
		}
		clear(now)
		if n > 1 {
			_ = json.Unmarshal([]byte(f.designs[n-2]), &now)
		}
	case "reset":
		if len(a) == 1 {
			clear(now)
		}
		for _, field := range a[1:] {
			top, _, _ := strings.Cut(field, ".")
			delete(now, top)
		}
	}
	return keep([]string{"strip"})
}

// widget keeps a source as one more field. A main.qml with "oops" in it is refused.
func (f *fake) widget(a []string, input string, now map[string]json.RawMessage, keep func([]string) (string, error)) (string, error) {
	field, dry := "widgets."+a[1], slices.Contains(a, "--dry-run")
	had := now[field]
	switch a[0] {
	case "show":
		if had == nil {
			return `{"ok":false,"errors":[{"field":"name","text":"there is no such widget"}]}`, &ExitError{Code: 1}
		}
		return `{"ok":true,"state":"failed","error":{"text":"clock is not defined","file":"main.qml","line":3,"time":5},` + strings.TrimPrefix(string(had), "{"), nil
	case "put":
		if strings.Contains(input, "oops") {
			return `{"ok":false,"errors":[{"field":"files.main.qml","text":"line 1: this is not QML"}]}`, &ExitError{Code: 1}
		}
		now[field], _ = json.Marshal(json.RawMessage(input)) // as keep writes it
	case "remove":
		delete(now, field)
	}
	if string(now[field]) == string(had) {
		return `{"ok":true,"changed":[],"notes":[],"new":false,"title":{"tr":"Saat","en":"Clock"}}`, nil
	}
	said := fmt.Sprintf(`{"ok":true,"changed":[%q],"notes":[]`, field+".source")
	if !dry {
		said, _ = keep([]string{field + ".source"})
		said = strings.TrimSuffix(said, "}\n")
	}
	return said + fmt.Sprintf(`,"new":%v,"title":{"tr":"Saat","en":"Clock"}}`, had == nil), nil
}

func (f *fake) inUse() string {
	if n := len(f.designs); n > 0 && f.designs[n-1] != "{}" {
		return f.designs[n-1]
	}
	return ""
}

func TestPartsOf(t *testing.T) {
	for in, want := range map[string][2]string{
		"":                               {"", ""},
		"name version nonsense.x":        {"", ""},
		"icons":                          {"Simgeler", "Icons"},
		"cursor.size":                    {"İmleç", "The pointer"},
		"panel.radius widgets.saat.x":    {"Yan panel ve masaüstündeki parçalar", "The side panel and things on the desktop"},
		"colors.night.accent colors.day": {"Renkler", "Colours"},
		"colors.night strip.position terminal.size":         {"Renkler, çizgi ve terminal", "Colours, the strip and the terminal"},
		"look colors fonts wallpaper strip windows":         {"Gece ve gündüz, renkler, yazı tipleri ve 3 şey daha", "Night and day, colours, fonts and 3 more things"},
		"keys.app:org.mozilla.firefox.desktop motion icons": {"Kısayollar, hareketler ve simgeler", "Shortcuts, motion and icons"},
	} {
		if got := partsOf(strings.Fields(in)); got.TR != want[0] || got.EN != want[1] {
			t.Errorf("%q: %+v", in, got)
		}
	}
}

// Whoever approves sees the whole design, what travels is only on stdin, and
// nothing is asked when nothing would change.
func TestDesignIsShownWhole(t *testing.T) {
	f := newFake(t)
	long := `{"name":"` + strings.Repeat("ş", 7000) + `"}`
	for part, code := range map[string]string{long: long, "{ \"keys\" : {\"field\": \"Meta\"} }": `{"keys":{"field":"Meta"}}`} {
		_, p, err := plan(t, f, api.Request{Tool: toolDesktop, Action: "design_apply", Args: args{"design": part}}, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Rows[len(p.Rows)-1].Code; got != code {
			t.Errorf("shown: %.60q, want %.60q", got, code)
		}
		if ran := f.ran[len(f.ran)-1]; ran.Input != code || !slices.Equal(ran.Args, []string{designer, "apply", "--dry-run"}) || ran.As != 1000 {
			t.Errorf("%.200v", ran)
		}
	}
	f.designs = []string{`{"motion":"off"}`}
	if _, p, err := plan(t, f, api.Request{Tool: toolDesktop, Action: "design_apply", Args: args{"design": `{"motion":"off"}`}}, false); err != nil || p.Nothing.Empty() {
		t.Error("it would be done again", err)
	}
}

// A change can fail although the look at it went well.
func TestDesignFailsLate(t *testing.T) {
	f := newFake(t)
	_, p, err := plan(t, f, api.Request{Tool: toolDesktop, Action: "design_undo", Args: args{"id": "7"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := do(t, p); err == nil || !strings.Contains(err.Error(), "there is no such change") || res.Back != nil {
		t.Errorf("%+v, %v", res, err)
	}
	f.programs["hale-design"] = func([]string) (string, error) { return `{"ok":false,"errors":[]}`, &ExitError{Code: 1, Text: "no"} }
	_, p, _ = plan(t, f, api.Request{Tool: toolDesktop, Action: "design_palette", Args: args{"file": "/x"}}, true)
	if _, err := do(t, p); err == nil || !strings.Contains(err.Error(), `{"ok":false`) {
		t.Error(err)
	}
}
