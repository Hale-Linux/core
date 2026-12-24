package action

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

// The design of a person (CONTRACTS.md, section 8). hale-design knows what can be
// changed, checks it and does it; here it becomes something that the person sees in
// the flow and can take back.

const (
	designer  = "/usr/bin/hale-design"
	maxDesign = 16 << 10
)

// The changes run one after the other, together with the others of the look.
var design = []*Def{
	{Tool: toolDesktop, Name: "design_show", Tier: policy.Read, Plan: designShow},
	{Tool: toolDesktop, Name: "design_palette", Tier: policy.Read, Args: []Arg{{Name: "file", Required: true, Check: picturePath}}, Plan: designPalette},
	{Tool: toolDesktop, Name: "design_apply", Tier: policy.Session, Lane: "look", Before: designTitles, Args: []Arg{{Name: "design", Required: true, Check: designJSON}}, Plan: designApply},
	{Tool: toolDesktop, Name: "design_undo", Tier: policy.Session, Lane: "look", Before: designTitles, Args: []Arg{{Name: "id", Check: designID}}, Plan: designUndo},
	{Tool: toolDesktop, Name: "design_reset", Tier: policy.Session, Lane: "look", Before: designTitles, Args: []Arg{{Name: "fields", Check: designFields}, {Name: "confirmed", Check: yesNo}}, Plan: designReset},
}

var designTitles = Titles{text.New("Masaüstünün tasarımı değişecek", "The design of the desktop will change"), text.New("Masaüstünün tasarımı değiştiriliyor", "Changing the design of the desktop"),
	text.New("Masaüstünün tasarımı değişti", "The design of the desktop changed"), text.New("Masaüstünün tasarımı değiştirilemedi", "The design of the desktop could not be changed"),
	text.New("Masaüstünün tasarımı değişmedi", "The design of the desktop was not changed")}

// designParts are the fields of a design in the words of a person.
var designParts = map[string]text.T{
	"look":      text.New("gece ve gündüz", "night and day"),
	"colors":    text.New("renkler", "colours"),
	"fonts":     text.New("yazı tipleri", "fonts"),
	"wallpaper": text.New("duvar kağıdı", "the wallpaper"),
	"strip":     text.New("çizgi", "the strip"),
	"windows":   text.New("pencereler", "windows"),
	"terminal":  text.New("terminal", "the terminal"),
	"icons":     text.New("simgeler", "icons"),
	"cursor":    text.New("imleç", "the pointer"),
	"motion":    text.New("hareketler", "motion"),
	"keys":      text.New("kısayollar", "shortcuts"),
	"panel":     text.New("yan panel", "the side panel"),
	"field":     text.New("yazı alanı", "the field"),
	"stream":    text.New("akış", "the stream"),
	"widgets":   text.New("masaüstündeki parçalar", "things on the desktop"),
}

// partsNamed is how many parts a sentence names before it only counts.
const partsNamed = 4

// partsOf names what the given fields belong to, such as "Renkler, çizgi ve
// terminal". It is empty when there is nothing to name.
func partsOf(fields []string) text.T {
	var tr, en []string
	for _, f := range fields {
		top, _, _ := strings.Cut(f, ".")
		part, ok := designParts[top]
		if ok && !slices.Contains(tr, part.TR) {
			tr, en = append(tr, part.TR), append(en, part.EN)
		}
	}
	if len(tr) == 0 {
		return text.T{}
	}
	if n := len(tr); n > partsNamed {
		tr = append(tr[:partsNamed-1:partsNamed-1], fmt.Sprintf("%d şey daha", n-partsNamed+1))
		en = append(en[:partsNamed-1:partsNamed-1], fmt.Sprintf("%d more things", n-partsNamed+1))
	}
	join := func(all []string, and string) string {
		last := len(all) - 1
		if last == 0 {
			return all[0]
		}
		return strings.Join(all[:last], ", ") + and + all[last]
	}
	first := func(s string, upper func(rune) rune) string {
		r, size := utf8.DecodeRuneInString(s)
		return string(upper(r)) + s[size:]
	}
	return text.New(first(join(tr, " ve "), unicode.TurkishCase.ToUpper), first(join(en, " and "), unicode.ToUpper))
}

// say puts the parts into sentences, or keeps the usual ones without any.
func say(parts text.T, will, done text.T) Titles {
	t := designTitles
	if !parts.Empty() {
		t.Will, t.Done = text.New(parts.TR+will.TR, parts.EN+will.EN), text.New(parts.TR+done.TR, parts.EN+done.EN)
	}
	return t
}

func designJSON(s string) (string, error) {
	var object map[string]json.RawMessage
	var small bytes.Buffer
	switch {
	case !utf8.ValidString(s):
		return "", errors.New("not plain text")
	case json.Unmarshal([]byte(s), &object) != nil || len(object) == 0:
		return "", errors.New("must be a JSON object with the fields that change")
	case json.Compact(&small, []byte(s)) != nil || small.Len() > maxDesign:
		return "", fmt.Errorf("longer than %d KB, send only the fields that change", maxDesign>>10)
	}
	return small.String(), nil
}

// Neither can begin with a dash and become an option.
var (
	designChange = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	designField  = regexp.MustCompile(`^[a-z][A-Za-z0-9_.:-]{0,199}$`)
)

func designID(s string) (string, error) { return matches(designChange, "id of a change")(s) }

func designFields(s string) (string, error) {
	var all []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if !designField.MatchString(f) {
			return "", fmt.Errorf("%q is not a field", text.Clean(f, 40))
		}
		if !slices.Contains(all, f) {
			all = append(all, f)
		}
	}
	if len(all) == 0 || len(all) > 50 {
		return "", errors.New("must be one to fifty names, such as strip colors.night")
	}
	slices.Sort(all)
	return strings.Join(all, " "), nil
}

func picturePath(s string) (string, error) {
	if len(s) > 4096 || !strings.HasPrefix(s, "/") || strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
		return "", errors.New("must be the whole path of a picture")
	}
	return s, nil
}

// changed is what hale-design says about a change.
type changed struct {
	OK      bool     `json:"ok"`
	Changed []string `json:"changed"`
	Notes   []text.T `json:"notes"`
	ID      string   `json:"id"`
	// These two are only there for a widget.
	New   bool   `json:"new"`
	Title text.T `json:"title"`
	// Widgets are all that are there after a change; nil when nothing is said about it.
	Widgets []string `json:"widgets"`
}

func (w *World) design(ctx context.Context, uid uint32, input string, args ...string) (string, error) {
	return w.Programs.Run(ctx, Program{As: uid, Name: "design", Input: input, Args: append([]string{designer}, args...)})
}

// change lets hale-design change something and reads what it says. What it refuses
// goes to the assistant word for word: field, reason and what can be done instead.
func (w *World) change(ctx context.Context, uid uint32, input string, args ...string) (changed, string, error) {
	out, err := w.design(ctx, uid, input, args...)
	out = strings.TrimSpace(out)
	var c changed
	if json.Unmarshal([]byte(out), &c) != nil {
		if err != nil {
			out = err.Error()
		}
		return c, "", problem("Masaüstünün tasarımı değiştirilemedi, hiçbir şey değişmedi.", "The design of the desktop could not be changed. Nothing is different.", out)
	}
	if !c.OK {
		return c, "", problem("Tasarımda olmayacak bir şey vardı, hiçbir şey değişmedi.", "Something in the design is not possible. Nothing was changed.", out)
	}
	return c, out, nil
}

// changing is the Do of everything that changes the design.
func (w *World) changing(uid uint32, input string, args []string, titles func(changed) Titles) func(context.Context, Tell) (Result, error) {
	return func(ctx context.Context, _ Tell) (Result, error) {
		c, out, err := w.change(ctx, uid, input, args...)
		if err != nil {
			return Result{}, err
		}
		res := Result{Output: out, Title: titles(c)}
		if len(c.Notes) > 0 {
			res.Detail = text.New(text.Clean(c.Notes[0].TR, 200), text.Clean(c.Notes[0].EN, 200))
		}
		// A widget that is gone has lost its grant, also when it comes back.
		if c.Widgets != nil && w.Grants.Keep(uid, c.Widgets) != nil {
			res.Detail = text.New("Kalkan parçaların izinleri geri alınamadı. Hale Merkezi’nden geri alabilirsin.", "The permissions of what is gone could not be taken back. You can do it in Hale Merkezi.")
		}
		if id, err := designID(c.ID); err == nil {
			res.Back = back(toolDesktop, "design_undo", map[string]string{"id": id})
		}
		return res, nil
	}
}

var (
	willChange  = text.New(" değişecek", " will change")
	didChange   = text.New(" değişti", " changed")
	itsNothing  = text.New("Zaten böyle.", "It is already like this.")
	restOfIt    = text.New("Masaüstü hemen değişir, açık programların kapanmaz.", "The desktop changes at once, open programs stay open.")
	labelDesign = text.New("Tasarım", "Design")
)

func designApply(ctx context.Context, w *World, c Call) (*Plan, error) {
	part := c.Args["design"]
	// A mistake comes to light before anybody is asked for approval.
	would, _, err := w.change(ctx, c.UID, part, "apply", "--dry-run")
	if err != nil {
		return nil, err
	}
	titles := func(c changed) Titles { return say(partsOf(c.Changed), willChange, didChange) }
	plan := &Plan{Titles: titles(would), Undo: undoYes, Rows: []api.Row{{Label: labelHappens, Text: restOfIt}, {Label: labelDesign, Text: labelDesign, Code: whole(part)}}}
	if len(would.Changed) == 0 {
		plan.Nothing = itsNothing
		return plan, nil
	}
	plan.Do = w.changing(c.UID, part, []string{"apply"}, titles)
	return plan, nil
}

func designUndo(_ context.Context, w *World, c Call) (*Plan, error) {
	args := []string{"undo"}
	if id := c.Args["id"]; id != "" {
		args = append(args, id)
	}
	titles := designTitles
	titles.Will, titles.Done = text.New("Önceki tasarıma dönülecek", "The design before will come back"), text.New("Önceki tasarıma dönüldü", "The design before is back")
	return &Plan{Titles: titles, Undo: undoYes, Rows: []api.Row{{Label: labelHappens, Text: restOfIt}},
		Do: w.changing(c.UID, "", args, func(changed) Titles { return titles })}, nil
}

func designReset(_ context.Context, w *World, c Call) (*Plan, error) {
	fields := strings.Fields(c.Args["fields"])
	titles := say(partsOf(fields), text.New(" ilk hâline dönecek", " will be as they came"), text.New(" ilk hâline döndü", " are as they came"))
	happens := restOfIt
	if len(fields) == 0 {
		if c.Args["confirmed"] != "true" {
			return nil, problem("Her şey ilk hâline dönmeden önce sana sorulacak, hiçbir şey değişmedi.", "You will be asked before everything goes back to how it came. Nothing was changed.",
				`This would take back everything the person has changed in the design. Ask in the chat first, and only after a clear yes send it again with "confirmed": "yes". To take back single parts, name them in "fields".`)
		}
		titles.Will, titles.Done = text.New("Masaüstü ilk hâline dönecek", "The desktop will look the way it came"), text.New("Masaüstü ilk hâline döndü", "The desktop looks the way it came")
		happens = text.New("Kendi yaptığın bütün tasarım değişiklikleri kalkar.", "Everything you changed in the design goes away.")
	}
	return &Plan{Titles: titles, Undo: undoYes, Rows: []api.Row{{Label: labelHappens, Text: happens}},
		Do: w.changing(c.UID, "", append([]string{"reset"}, fields...), func(changed) Titles { return titles })}, nil
}

// reading is the Do of those that only look.
func (w *World) reading(uid uint32, failed text.T, args ...string) func(context.Context, Tell) (Result, error) {
	return func(ctx context.Context, _ Tell) (Result, error) {
		out, err := w.design(ctx, uid, "", args...)
		if out = strings.TrimSpace(out); err != nil {
			if !json.Valid([]byte(out)) { // otherwise it says there what is wrong
				out = err.Error()
			}
			return Result{}, &Problem{Text: failed, Output: out}
		}
		return Result{Output: out}, nil
	}
}

func designShow(_ context.Context, w *World, c Call) (*Plan, error) {
	return &Plan{Titles: looking("Masaüstünün tasarımına bakılacak", "Look at the design of the desktop"), Undo: undoNil,
		Do: w.reading(c.UID, text.New("Masaüstünün tasarımı okunamadı.", "The design of the desktop cannot be read."), "show")}, nil
}

func designPalette(_ context.Context, w *World, c Call) (*Plan, error) {
	return &Plan{Titles: looking("Resmin renklerine bakılacak", "Look at the colours of a picture"), Undo: undoNil,
		Do: w.reading(c.UID, text.New("Bu resim okunamadı.", "This picture cannot be read."), "palette", c.Args["file"])}, nil
}
