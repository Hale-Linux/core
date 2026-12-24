package action

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/grants"
	"github.com/Hale-Linux/core/internal/text"
)

const everything = `{"enforces":["confined","host","calendar","tasks","media","weather"]}`

func about(allows string) string {
	return `{"title":{"tr":"Saat","en":"Clock"},"allows":` + allows + `}`
}

func withCalendar(f *fake) {
	raw := source(map[string]any{"widget.json": about(`["calendar"]`)})
	f.designs, f.enforces = []string{`{"widgets.saat":{"files":` + raw + `}}`}, everything
}

func allowed(f *fake, wishes ...string) {
	if err := f.Grants.Set(1000, "saat", grants.Grant{Allows: wishes, Title: text.New("Saat", "Clock")}); err != nil {
		f.t.Fatal(err)
	}
}

// has is what the clock may do now.
func (f *fake) has() string {
	all, err := f.Grants.All(1000)
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Join(all["saat"].Allows, " ")
}

func wishing(allows, main string) api.Request {
	return api.Request{Tool: toolDesktop, Action: "design_widget_put", Args: args{"name": "saat", "files": source(map[string]any{"widget.json": about(allows), "main.qml": main})}}
}

func TestWishes(t *testing.T) {
	for in, want := range map[string]string{
		`{}`:                                    "",
		`{"allows":null}`:                       "",
		`{"allows":[]}`:                         "",
		about(`["tasks","calendar"]`):           "calendar tasks",
		about(`["media","media"]`):              "media",
		about(`["host:api.open-meteo.com"]`):    "host:api.open-meteo.com",
		about(`["host:xn--hava-0ya.com.tr"]`):   "host:xn--hava-0ya.com.tr",
		about(`["weather","tasks","calendar"]`): "calendar tasks weather",
	} {
		if got, _, err := wishesOf(in); err != nil || strings.Join(got, " ") != want {
			t.Errorf("%s: %q, %v", in, got, err)
		}
	}
	for _, wish := range []string{"", "calendar ", "Calendar", "keyboard", "host", "host:", "host:localhost", "host:com", "host:127.0.0.1", "host:2130706433", "host:0x7f.1", "host:1.2.3.4", "host:[::1]",
		"host:api.example.org:80", "host:api.example.org/x", "host:https://api.example.org", "host:*.example.org", "host:API.example.org", "host:hava.çom", "host:api.example.org.", "host:.example.org", "host:a..org",
		"host:-a.example.org", "host:user@example.org", "host:router.local", "host:nas.lan", "host:x.localhost", "host:1.168.192.in-addr.arpa", "host:x.home.arpa", "host:api.example.org\n", "host:" + strings.Repeat("a.", 130) + "org",
		"file:notlar", "file:/etc/passwd"} {
		raw, _ := compact([]string{wish})
		_, _, err := wishesOf(about(raw))
		p := (*Problem)(nil)
		if !errors.As(err, &p) {
			t.Errorf("%q is let through", wish)
			continue
		}
		sentence(t, p.Text)
	}
	for _, list := range []string{`"calendar"`, `{"calendar":true}`, `[1]`, `["host:a.org","host:b.org"]`, `["host:a.org","calendar"]`} {
		if _, _, err := wishesOf(about(list)); err == nil {
			t.Errorf("%s is let through", list)
		}
	}
	for _, wish := range []string{"calendar", "tasks", "media", "weather", "host:a.org"} {
		sentence(t, Sentence(wish))
	}
}

// The sentences on the screen are only shown when the runner says that it keeps to them.
func TestOnlyWhatIsEnforced(t *testing.T) {
	f := newFake(t)
	for _, said := range []string{"", "yes", "null", "{}", `{"enforces":[]}`, `{"enforces":["calendar"]}`, `{"enforces":["confined"]}`, `{"enforces":["confined","host","media"]}`} {
		f.enforces = said
		if _, _, err := plan(t, f, wishing(`["calendar"]`, "Item {}"), false); err == nil || !strings.Contains(err.Error(), "is not enforced") {
			t.Errorf("%q is enough: %v", said, err)
		}
	}
	f.programs["hale-widgets"] = func([]string) (string, error) { return everything, &ExitError{Code: 1} }
	if _, _, err := plan(t, f, wishing(`["calendar"]`, "Item {}"), false); err == nil {
		t.Error("a runner that fails is believed")
	}
	// A widget that wishes for nothing does not need any of that.
	if _, p, err := plan(t, f, wishing(`[]`, "Item {}"), false); err != nil || p.Hold {
		t.Error(p, err)
	}
}

func TestGrantsOfAWidget(t *testing.T) {
	f := newFake(t)
	f.enforces = everything
	last := ""
	// put sends a widget and says whether the person was asked.
	put := func(allows, main string) (*Plan, bool) {
		t.Helper()
		_, p, err := plan(t, f, wishing(allows, main), false)
		if err != nil {
			t.Fatal(err)
		}
		sentences(t, p)
		had := f.has()
		if p.Do == nil {
			t.Fatal("nothing to do")
		}
		if f.has() != had {
			t.Error("something was allowed before the person was asked")
		}
		res, err := do(t, p)
		if err != nil {
			t.Fatal(err)
		}
		last = res.Detail.EN
		return p, p.Hold
	}
	labels := func(p *Plan) (out []string) {
		for _, r := range p.Rows[1 : len(p.Rows)-1] {
			out = append(out, r.Label.EN)
		}
		return out
	}
	p, asked := put(`["calendar"]`, "Item { x: 1 }")
	if !asked || f.has() != "calendar" || !slices.Equal(labels(p), []string{"What it may do", "What it cannot do", "For how long"}) {
		t.Errorf("a new one: %v, %q, %q", asked, f.has(), labels(p))
	}
	if _, asked := put(`["calendar"]`, "Item { x: 2 }"); asked {
		t.Error("the same wishes are asked for again")
	}
	if _, asked := put(`[]`, "Item { x: 3 }"); asked || f.has() != "calendar" {
		t.Error("fewer wishes are asked for")
	}
	p, asked = put(`["calendar","tasks"]`, "Item { x: 4 }")
	if !asked || f.has() != "calendar tasks" || !slices.Equal(labels(p), []string{"What it wants now", "What you allowed before", "What it cannot do", "For how long"}) {
		t.Errorf("more wishes: %v, %q, %q", asked, f.has(), labels(p))
	}
	p, asked = put(`["host:api.example.org"]`, "Item { x: 5 }")
	if !asked || f.has() != "host:api.example.org" || p.Rows[1].Code != "api.example.org" {
		t.Errorf("a host: %v, %q", asked, f.has())
	}
	if _, asked = put(`["host:api.example.org"]`, "Item { x: 6 }"); asked || !strings.Contains(last, "api.example.org") {
		t.Errorf("the stream does not say where it connects to: %v %q", asked, last)
	}
	if _, asked = put(`["host:api.example.com"]`, "Item { x: 7 }"); !asked || f.has() != "host:api.example.com" {
		t.Error("another host is not asked for")
	}
	if _, asked = put(`["calendar"]`, "Item { x: 8 }"); !asked {
		t.Error("what was allowed long ago still counts")
	}
}

// Gone is gone, also when the widget comes back.
func TestGrantEnds(t *testing.T) {
	remove := api.Request{Tool: toolDesktop, Action: "design_widget_remove", Args: args{"name": "saat"}}
	reset := api.Request{Tool: toolDesktop, Action: "design_reset", Args: args{"confirmed": "yes"}}
	for _, r := range []api.Request{remove, reset} {
		f := newFake(t)
		withCalendar(f)
		allowed(f, "calendar")
		_, p, err := plan(t, f, r, false)
		if err != nil {
			t.Fatal(err)
		}
		res, err := do(t, p)
		if err != nil || f.has() != "" {
			t.Fatalf("%s: still allowed: %q, %v", r.Action, f.has(), err)
		}
		if _, p, err = plan(t, f, *res.Back, true); err != nil {
			t.Fatal(err)
		}
		if _, err := do(t, p); err != nil || !strings.Contains(f.inUse(), "saat") || f.has() != "" {
			t.Errorf("%s: the undo brought it back: %q, %v", r.Action, f.has(), err)
		}
		// Now the same source again: only the grant is missing.
		_, p, err = plan(t, f, api.Request{Tool: toolDesktop, Action: "design_widget_allow", Args: args{"name": "saat"}}, false)
		if err != nil || !p.Nothing.Empty() || p.Rows[0].Text != private["calendar"] {
			t.Errorf("%+v, %v", p, err)
		}
	}
	// What is left of an older widget with this name does not count for a new one.
	f := newFake(t)
	f.enforces = everything
	allowed(f, "calendar")
	if _, p, err := plan(t, f, wishing(`["calendar"]`, "Item {}"), false); err != nil || !p.Hold {
		t.Error("a new widget got an old grant", err)
	}
}

func TestSameSourceWithoutGrant(t *testing.T) {
	f := newFake(t)
	f.enforces = everything
	r := wishing(`["calendar"]`, "Item {}")
	_, p, err := plan(t, f, r, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err != nil {
		t.Fatal(err)
	}
	if err := f.Grants.Drop(1000, "saat"); err != nil {
		t.Fatal(err)
	}
	if _, p, err = plan(t, f, r, false); err != nil || !p.Hold || !p.Nothing.Empty() {
		t.Fatalf("%+v, %v", p, err)
	}
	if _, err := do(t, p); err != nil || f.has() != "calendar" || len(f.designs) != 1 {
		t.Errorf("%q, %v", f.has(), err)
	}
}

func TestGrantCannotBeKept(t *testing.T) {
	f := newFake(t)
	f.enforces = everything
	_, p, err := plan(t, f, wishing(`["calendar"]`, "Item {}"), false)
	if err != nil {
		t.Fatal(err)
	}
	// A file where the folder should be.
	f.Grants.Dir = filepath.Join(f.Root, "not")
	if err := os.WriteFile(f.Grants.Dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := do(t, p); err == nil && !strings.Contains(res.Detail.EN, "without") {
		t.Errorf("the person does not hear of it: %+v", res)
	}
}
