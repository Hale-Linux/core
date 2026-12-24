package action

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

// Widgets that the assistant writes (CONTRACTS.md, section 8). hale-design keeps the
// source and says no to what it does not like. Here only the size and the shape are
// checked, so that nothing else gets as far as a program.

const (
	widgetFiles = 16
	widgetText  = 256 << 10 // of all texts together
	widgetAll   = 1 << 20   // of all files together
	widgetInput = 3 << 19   // what hale-design reads
	widgetShown = 4 << 10   // letters of main.qml on the approval screen
	widgetMain  = "main.qml"
	widgetAbout = "widget.json"
	keepFile    = `{"keep":true}` // instead of a file: as it is now
)

var widgetArg = Arg{Name: "name", Required: true,
	Check: matches(regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`), "name of a widget: small letters, digits and dashes, at most 32")}

var widgets = []*Def{
	{Tool: toolDesktop, Name: "design_widget_show", Tier: policy.Read, Long: true, Args: []Arg{widgetArg}, Plan: widgetShow},
	{Tool: toolDesktop, Name: "design_widget_put", Tier: policy.Session, Lane: "look", Before: designTitles,
		Args: []Arg{widgetArg, {Name: "files", Required: true, Large: true, Check: widgetSource}, {Name: "place", Check: designJSON}}, Plan: widgetPut},
	{Tool: toolDesktop, Name: "design_widget_remove", Tier: policy.Session, Lane: "look", Before: designTitles, Args: []Arg{widgetArg}, Plan: widgetRemove},
}

var widgetFile = regexp.MustCompile(`^(widget\.json|[A-Za-z0-9][A-Za-z0-9._-]{0,59}\.(qml|js|svg|png))$`)

// widgetSource checks {"main.qml": "TEXT", "icon.png": {"base64": "..."}, "clock.js": {"keep": true}}.
func widgetSource(s string) (string, error) {
	var files map[string]json.RawMessage
	if !utf8.ValidString(s) || json.Unmarshal([]byte(s), &files) != nil {
		return "", errors.New(`must be a JSON object such as {"main.qml": "TEXT", "widget.json": "TEXT"}`)
	}
	if len(files) > widgetFiles {
		return "", fmt.Errorf("more than %d files", widgetFiles)
	}
	texts, size := 0, 0
	out := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !widgetFile.MatchString(name) {
			return "", fmt.Errorf("%q is not possible: only %s and names that end in .qml, .js, .svg or .png, without folders", text.Clean(name, 40), widgetAbout)
		}
		var words *string
		if json.Unmarshal(files[name], &words) == nil && words != nil {
			if strings.ContainsRune(*words, 0) {
				return "", fmt.Errorf("%s is not plain text", name)
			}
			texts, size = texts+len(*words), size+len(*words)
			out[name] = *words
			continue
		}
		if string(bytes.Join(bytes.Fields(files[name]), nil)) == keepFile && name != widgetAbout { // the wishes are in that one
			out[name] = json.RawMessage(keepFile)
			continue
		}
		var coded map[string]string
		if json.Unmarshal(files[name], &coded) != nil || len(coded) != 1 || coded["base64"] == "" {
			return "", fmt.Errorf(`%s must be a text, or {"base64": "..."} for a picture, or {"keep": true}`, name)
		}
		if ext := path.Ext(name); ext != ".png" && ext != ".svg" {
			return "", fmt.Errorf("%s has to be sent as text, only pictures can be base64", name)
		}
		raw, err := base64.StdEncoding.DecodeString(coded["base64"])
		if err != nil {
			return "", fmt.Errorf("%s is not valid base64", name)
		}
		size += len(raw)
		out[name] = map[string]string{"base64": base64.StdEncoding.EncodeToString(raw)}
	}
	main, sent := out[widgetMain].(string)
	about, _ := out[widgetAbout].(string)
	var object map[string]json.RawMessage
	switch {
	case texts > widgetText:
		return "", fmt.Errorf("more than %d KB of text", widgetText>>10)
	case size > widgetAll:
		return "", fmt.Errorf("more than %d MB in all", widgetAll>>20)
	case out[widgetMain] == nil || sent && strings.TrimSpace(main) == "":
		return "", errors.New(widgetMain + " is missing")
	case json.Unmarshal([]byte(about), &object) != nil || object == nil:
		return "", errors.New(widgetAbout + " is missing or not a JSON object")
	}
	return compact(out)
}

// compact writes JSON without making letters longer that need not be.
func compact(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return strings.TrimSpace(b.String()), err
}

// plainTitle is what the author of a widget calls it, without marks that could end the
// quotation around it.
func plainTitle(s string) string {
	return text.Clean(strings.NewReplacer("“", "", "”", "", `"`, "").Replace(s), 40)
}

// widgetTitles names the widget in the words of its author, always in quotation
// marks, so that they cannot pass for words of Hale.
func widgetTitles(c changed, will, did, someWill, someDid text.T) Titles {
	t := designTitles
	tr, en := plainTitle(c.Title.TR), plainTitle(c.Title.EN)
	if tr == "" || en == "" {
		t.Will, t.Done = someWill, someDid
		return t
	}
	t.Will, t.Done = text.New("“"+tr+"” "+will.TR, "“"+en+"” "+will.EN), text.New("“"+tr+"” "+did.TR, "“"+en+"” "+did.EN)
	return t
}

func widgetPutTitles(c changed) Titles {
	if c.New {
		return widgetTitles(c, text.New("masaüstüne eklenecek", "will be added to the desktop"), text.New("masaüstüne eklendi", "was added to the desktop"),
			text.New("Masaüstüne yeni bir parça eklenecek", "Something new will be added to the desktop"), text.New("Masaüstüne yeni bir parça eklendi", "Something new was added to the desktop"))
	}
	return widgetTitles(c, text.New("değişecek", "will change"), text.New("değişti", "changed"),
		text.New("Masaüstündeki bir parça değişecek", "Something on the desktop will change"), text.New("Masaüstündeki bir parça değişti", "Something on the desktop changed"))
}

func widgetGoneTitles(c changed) Titles {
	return widgetTitles(c, text.New("masaüstünden kalkacak", "will be taken off the desktop"), text.New("masaüstünden kalktı", "was taken off the desktop"),
		text.New("Masaüstündeki bir parça kalkacak", "Something will be taken off the desktop"), text.New("Masaüstündeki bir parça kalktı", "Something was taken off the desktop"))
}

// widget plans a change of one widget. hale-design looks at it before anybody is
// asked, so that mistakes come to light first.
func (w *World) widget(ctx context.Context, c Call, verb, input string, titles func(changed) Titles, nothing text.T) (*Plan, changed, error) {
	args := []string{"widget", verb, c.Args["name"]}
	would, _, err := w.change(ctx, c.UID, input, append(slices.Clone(args), "--dry-run")...)
	if err != nil {
		return nil, would, err
	}
	plan := &Plan{Titles: titles(would), Undo: undoYes, Rows: []api.Row{{Label: labelHappens, Text: restOfIt}}}
	if len(would.Changed) == 0 {
		plan.Nothing = nothing
		return plan, would, nil
	}
	plan.Do = w.changing(c.UID, input, args, titles)
	return plan, would, nil
}

func widgetPut(ctx context.Context, w *World, c Call) (*Plan, error) {
	sent := map[string]json.RawMessage{"files": json.RawMessage(c.Args["files"])}
	if place := c.Args["place"]; place != "" {
		sent["place"] = json.RawMessage(place)
	}
	input, err := compact(sent)
	if err != nil {
		return nil, err
	}
	if len(input) > widgetInput {
		return nil, problem("Bu parça çok büyük, hiçbir şey değişmedi.", "This is too large. Nothing was changed.", "written as JSON the files are longer than 1.5 MB")
	}
	var files map[string]json.RawMessage
	var main, about string
	_ = json.Unmarshal([]byte(c.Args["files"]), &files)
	_ = json.Unmarshal(files[widgetMain], &main)
	_ = json.Unmarshal(files[widgetAbout], &about)
	wishes, _, err := wishesOf(about)
	if err != nil {
		return nil, err
	}
	plan, would, err := w.widget(ctx, c, "put", input, widgetPutTitles, itsNothing)
	if err != nil {
		return nil, err
	}
	p, err := w.permit(ctx, c, wishes, would.Title, would.New)
	if err != nil {
		return nil, err
	}
	if p.needed && plan.Do == nil { // the source is the same, only the grant is missing
		plan, err = widgetAllow(ctx, w, c)
		if err == nil {
			plan.Hold = true
		}
		return plan, err
	}
	if p.needed {
		plan.Hold = true
		plan.Rows = append(plan.Rows, p.rows()...)
	}
	if do := plan.Do; do != nil && len(wishes) > 0 {
		plan.Do = func(ctx context.Context, tell Tell) (Result, error) {
			res, err := do(ctx, tell)
			if err != nil {
				return res, err
			}
			if reach := p.reach(); !reach.Empty() {
				res.Detail = reach
			}
			// Written last: when it stops in between, the widget has no rights.
			if p.needed && w.keep(p) != nil {
				res.Detail = text.New("İzni kaydedilemedi, parça izinsiz çalışıyor.", "The permission could not be kept, so it runs without.")
			}
			return res, nil
		}
	}
	// Nobody reads 256 KB on a screen for approvals, and it would not fit through to it.
	// What is left out is said there, and the hash of the approval covers all of it.
	plan.Rows = append(plan.Rows, api.Row{Label: text.New("İçindekiler", "What is in it"), Text: text.New(fmt.Sprintf("%d dosya", len(files)), fmt.Sprintf("%d files", len(files))),
		Code: strings.TrimSpace(strings.Join(slices.Sorted(maps.Keys(files)), "\n") + "\n\n" + text.Code(main, widgetShown))})
	return plan, nil
}

func widgetRemove(ctx context.Context, w *World, c Call) (*Plan, error) {
	plan, _, err := w.widget(ctx, c, "remove", "", widgetGoneTitles, text.New("Zaten yok.", "It is not there."))
	if err != nil || plan.Do == nil {
		return plan, err
	}
	do := plan.Do
	plan.Do = func(ctx context.Context, tell Tell) (Result, error) {
		// First, so that nothing is left of it whatever happens then.
		if err := w.Grants.Drop(c.UID, c.Args["name"]); err != nil {
			return Result{}, err
		}
		return do(ctx, tell)
	}
	return plan, nil
}

func widgetShow(_ context.Context, w *World, c Call) (*Plan, error) {
	return &Plan{Titles: looking("Masaüstündeki bir parçaya bakılacak", "Look at something on the desktop"), Undo: undoNil,
		Do: w.reading(c.UID, text.New("Bu parça okunamadı.", "It cannot be read."), "widget", "show", c.Args["name"])}, nil
}
