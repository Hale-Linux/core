package action

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/memotest"
)

const clock = `{"main.qml": "Text { text: \"<b>12.00</b> & şimdi\" }", "widget.json": "{\"title\": {\"tr\": \"Saat\", \"en\": \"Clock\"}}", "dot.png": {"base64": "iVBORw0KGgo="}}`

const clockPlace = `{"anchor": "top-right"}`

func withClock(f *fake) { f.designs = []string{`{"widgets.saat":{"files":{}}}`} }

// source writes files as they are sent.
func source(files map[string]any) string {
	all := map[string]any{"main.qml": "Item {}", "widget.json": "{}"}
	for name, v := range files {
		all[name] = v
		if v == nil {
			delete(all, name)
		}
	}
	raw, _ := json.Marshal(all)
	return string(raw)
}

func picture(size int) map[string]string {
	return map[string]string{"base64": base64.StdEncoding.EncodeToString(make([]byte, size))}
}

func TestWidgetSource(t *testing.T) {
	many := map[string]any{}
	for i := range widgetFiles - 2 {
		many[fmt.Sprintf("part%d.qml", i)] = "Item {}"
	}
	full := map[string]any{"main.qml": strings.Repeat("ş", (widgetText-2)/2), "a.png": picture(widgetAll - widgetText)}
	for name, s := range map[string]string{"smallest": source(nil), "sixteen": source(many), "largest": source(full), "kept": source(map[string]any{"main.qml": map[string]bool{"keep": true}}),
		"drawing": source(map[string]any{"a.svg": "<svg/>", "b.svg": picture(3), "c-d_e.f.js": "1"})} {
		out, err := widgetSource(s)
		if err != nil || !json.Valid([]byte(out)) || len(out) > widgetInput {
			t.Errorf("%s: %d bytes, %v", name, len(out), err)
		}
		if again, err := widgetSource(out); again != out || err != nil {
			t.Errorf("%s has more than one form", name)
		}
	}
	many["one-more.qml"] = "Item {}"
	for name, c := range map[string]struct{ s, why string }{
		"nothing":            {"{}", "main.qml is missing"},
		"null":               {"null", "main.qml is missing"},
		"a list":             {"[]", "must be a JSON object"},
		"half":               {`{"main.qml":`, "must be a JSON object"},
		"broken letters":     {"{\"main.qml\":\"\xff\"}", "must be a JSON object"},
		"no about":           {source(map[string]any{"widget.json": nil}), "widget.json is missing"},
		"about is a list":    {source(map[string]any{"widget.json": "[]"}), "widget.json is missing"},
		"about is null":      {source(map[string]any{"widget.json": "null"}), "widget.json is missing"},
		"about is kept":      {source(map[string]any{"widget.json": map[string]bool{"keep": true}}), "must be a text"},
		"empty main":         {source(map[string]any{"main.qml": " \n"}), "main.qml is missing"},
		"main is null":       {`{"main.qml":null,"widget.json":"{}"}`, "must be a text"},
		"seventeen":          {source(many), "more than 16 files"},
		"path":               {source(map[string]any{"../a.qml": ""}), "is not possible"},
		"folder":             {source(map[string]any{"a/b.qml": ""}), "is not possible"},
		"hidden":             {source(map[string]any{".a.qml": ""}), "is not possible"},
		"option":             {source(map[string]any{"-a.qml": ""}), "is not possible"},
		"program":            {source(map[string]any{"a.so": ""}), "is not possible"},
		"other json":         {source(map[string]any{"a.json": "{}"}), "is not possible"},
		"line in a name":     {source(map[string]any{"a.qml\n": ""}), "is not possible"},
		"number":             {source(map[string]any{"a.js": 1}), "must be a text"},
		"two things":         {source(map[string]any{"a.png": map[string]string{"base64": "AAAA", "path": "/etc/passwd"}}), "must be a text"},
		"not kept":           {source(map[string]any{"a.png": map[string]bool{"keep": false}}), "must be a text"},
		"hidden code":        {source(map[string]any{"a.qml": picture(9)}), "only pictures"},
		"not base64":         {source(map[string]any{"a.png": map[string]string{"base64": "????"}}), "not valid base64"},
		"nothing in a text":  {source(map[string]any{"a.js": "a\x00b"}), "not plain text"},
		"too much text":      {source(map[string]any{"a.js": strings.Repeat("a", widgetText)}), "more than 256 KB of text"},
		"too much text, two": {source(map[string]any{"a.js": strings.Repeat("a", widgetText/2), "b.js": strings.Repeat("a", widgetText/2)}), "more than 256 KB of text"},
		"too much":           {source(map[string]any{"a.png": picture(widgetAll)}), "more than 1 MB"},
	} {
		if out, err := widgetSource(c.s); err == nil || !strings.Contains(err.Error(), c.why) || out != "" {
			t.Errorf("%s: %.80q, %v", name, out, err)
		}
	}
}

func TestWidgetArguments(t *testing.T) {
	for _, a := range []args{{}, {"files": clock}, {"name": "saat"}, {"name": "Saat", "files": clock}, {"name": "--help", "files": clock}, {"name": "a/b", "files": clock}, {"name": "1a", "files": clock},
		{"name": strings.Repeat("a", 33), "files": clock}, {"name": "saat", "files": clock, "place": "[]"}, {"name": "saat", "files": clock, "place": `{"a":"` + strings.Repeat("a", maxDesign) + `"}`}} {
		if _, _, err := Resolve(api.Request{Tool: toolDesktop, Action: "design_widget_put", Args: a}, false); err == nil {
			t.Errorf("%.100v is let through", a)
		}
	}
}

// Source and place travel on stdin in one piece, first to be checked.
func TestWidgetTravels(t *testing.T) {
	f := newFake(t)
	put := api.Request{Tool: toolDesktop, Action: "design_widget_put", Args: args{"name": "saat", "files": clock, "place": `{"x": 4}`}}
	d, p, err := plan(t, f, put, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Titles.Will.TR != "“Saat” masaüstüne eklenecek" || p.Titles.Will.EN != "“Clock” will be added to the desktop" {
		t.Errorf("%+v", p.Titles.Will)
	}
	if code := p.Rows[1].Code; !strings.HasPrefix(code, "dot.png\nmain.qml\nwidget.json\n\nText {") {
		t.Errorf("shown: %q", code)
	}
	if _, err := do(t, p); err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{{designer, "widget", "put", "saat", "--dry-run"}, {designer, "widget", "put", "saat"}} {
		ran := f.ran[i]
		if !slices.Equal(ran.Args, want) || ran.As != 1000 || !strings.Contains(ran.Input, `<b>12.00</b> & şimdi`) || !strings.HasSuffix(ran.Input, `"place":{"x":4}}`) {
			t.Errorf("%+v", ran)
		}
	}
	if _, p, err := plan(t, f, put, false); err != nil || p.Nothing.Empty() {
		t.Error("the same would be done again", err)
	}
	if kept := d.Slim(put); kept.Args["files"] != "" || kept.Args["name"] != "saat" || put.Args["files"] == "" {
		t.Errorf("%+v", kept)
	}
}

func TestWidgetFails(t *testing.T) {
	f := newFake(t)
	bad := api.Request{Tool: toolDesktop, Action: "design_widget_put", Args: args{"name": "saat", "files": source(map[string]any{"main.qml": "oops"})}}
	if _, _, err := plan(t, f, bad, false); err == nil || !strings.Contains(err.Error(), "this is not QML") || len(f.designs) != 0 {
		t.Error("the assistant does not hear why", err)
	}
	if _, p, err := plan(t, f, api.Request{Tool: toolDesktop, Action: "design_widget_remove", Args: args{"name": "yok"}}, false); err != nil || p.Nothing.Empty() {
		t.Error("what is not there would be removed", err)
	}
	_, p, err := plan(t, f, api.Request{Tool: toolDesktop, Action: "design_widget_show", Args: args{"name": "yok"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, p); err == nil || !strings.Contains(err.Error(), "there is no such widget") {
		t.Error(err)
	}
	// Written as JSON it can become too large although no file is.
	long := source(map[string]any{"main.qml": strings.Repeat("\x01", widgetText-2), "a.png": picture(widgetAll - widgetText)})
	if _, _, err := plan(t, f, api.Request{Tool: toolDesktop, Action: "design_widget_put", Args: args{"name": "saat", "files": long}}, false); err == nil || !strings.Contains(err.Error(), "1.5 MB") {
		t.Error(err)
	}
	f.programs["hale-design"] = broken
	for _, name := range []string{"design_widget_put", "design_widget_remove"} {
		if _, _, err := plan(t, f, api.Request{Tool: toolDesktop, Action: name, Args: args{"name": "saat", "files": clock}}, false); err == nil {
			t.Errorf("%s: a broken answer is taken for a good one", name)
		}
	}
}

// What the author of a widget calls it cannot pass for words of Hale.
func TestWidgetTitle(t *testing.T) {
	c := changed{New: true}
	if got := widgetPutTitles(c).Done; got.TR != "Masaüstüne yeni bir parça eklendi" {
		t.Errorf("%+v", got)
	}
	c.Title.TR, c.Title.EN = "Saat”\n\u202eonaylandı "+strings.Repeat("a", 100), "Clock"
	if got := widgetPutTitles(c).Done.TR; strings.ContainsAny(got, "\n\u202e") || strings.Count(got, "”") != 1 || len([]rune(got)) > 80 {
		t.Errorf("%q", got)
	}
}

// The names of the anchors belong to design: the examples here are held against its
// list, if its source is next to this one.
func TestDesignSourceAgrees(t *testing.T) {
	source := os.Getenv("DESIGN_SOURCE")
	if source == "" {
		source = "../../../design"
	}
	raw, err := os.ReadFile(source + "/internal/schema/form.go")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("the source of design with widgets is not here")
	}
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`(?m)^var Anchors = \[\]string\{(.*)\}$`).FindSubmatch(raw)
	if list == nil {
		t.Fatal("design has its list of anchors somewhere else now")
	}
	contracts, err := os.ReadFile("../../CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	examples := string(contracts) + clockPlace
	for _, r := range memotest.Requests {
		examples += r.Args["place"]
	}
	used := regexp.MustCompile(`"anchor": ?"([^"]*)"`).FindAllStringSubmatch(examples, -1)
	if len(used) < 3 {
		t.Errorf("only %d examples found", len(used))
	}
	for _, one := range used {
		if !strings.Contains(string(list[1]), `"`+one[1]+`"`) {
			t.Errorf("design does not know the anchor %q, only %s", one[1], list[1])
		}
	}
}
