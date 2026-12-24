package action

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/text"
)

// speaker is a sound output or a microphone, as pactl describes it.
type speaker struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Properties  map[string]string `json:"properties"`
	input       bool
}

func (s speaker) label() text.T { return text.Same(text.Clean(s.Description, 60)) }

func (s speaker) is(want string) bool {
	return s.Name == want || s.Properties["object.id"] == want || strings.EqualFold(s.Description, want)
}

// pactl asks the sound server of the person.
func pactl(ctx context.Context, w *World, uid uint32, args ...string) (string, error) {
	return w.Programs.Run(ctx, Program{As: uid, Look: true, Args: append([]string{"/usr/bin/pactl"}, args...)})
}

func speakers(ctx context.Context, w *World, uid uint32) ([]speaker, error) {
	var all []speaker
	for _, kind := range []string{"sinks", "sources"} {
		out, err := pactl(ctx, w, uid, "--format=json", "list", kind)
		var some []speaker
		if err == nil {
			err = json.Unmarshal([]byte(out), &some)
		}
		if err != nil {
			return nil, problem("Ses sistemine ulaşılamadı.", "The sound system cannot be reached.", err.Error())
		}
		for _, s := range some {
			// What a sink plays can be recorded, but nobody means that by a microphone.
			if s.input = kind == "sources"; !s.input || !strings.HasSuffix(s.Name, ".monitor") {
				all = append(all, s)
			}
		}
	}
	return all, nil
}

func soundRoute(ctx context.Context, w *World, c Call) (*Plan, error) {
	all, err := speakers(ctx, w, c.UID)
	if err != nil {
		return nil, err
	}
	want := c.Args["node_id"]
	found := slices.DeleteFunc(slices.Clone(all), func(s speaker) bool { return !s.is(want) })
	if len(found) == 0 && len(want) >= 3 {
		found = slices.DeleteFunc(slices.Clone(all), func(s speaker) bool {
			return !strings.Contains(strings.ToLower(s.Description), strings.ToLower(want))
		})
	}
	if len(found) > 1 && !found[0].input && found[1].input {
		found = found[:1] // a headset is both; its speaker is meant
	}
	if want == "" || len(found) != 1 {
		var b strings.Builder
		b.WriteString("Choose one of these as node_id:\n")
		for _, s := range all {
			kind := "output"
			if s.input {
				kind = "input"
			}
			fmt.Fprintf(&b, "%s: %s (%s)\n", s.Properties["object.id"], s.Description, kind)
		}
		return nil, problem("Hangi ses aygıtı olduğu anlaşılmadı.", "It is not clear which sound device is meant.", b.String())
	}
	target := found[0]
	get, set := "get-default-sink", "set-default-sink"
	titles := Titles{text.New("Ses çıkışı değişecek", "The sound output will change"), text.New("Ses çıkışı değiştiriliyor", "Changing the sound output"),
		text.New("Ses artık buradan geliyor: %s", "Sound now comes from %s"), text.New("Ses çıkışı değiştirilemedi", "The sound output could not be changed"),
		text.New("Ses çıkışı değişmedi", "The sound output was not changed")}
	change := text.New("Ses buradan gelir: %s.", "Sound comes from %s.")
	if target.input {
		get, set = "get-default-source", "set-default-source"
		titles = Titles{text.New("Mikrofon değişecek", "The microphone will change"), text.New("Mikrofon değiştiriliyor", "Changing the microphone"),
			text.New("Mikrofon artık bu: %s", "The microphone is now %s"), text.New("Mikrofon değiştirilemedi", "The microphone could not be changed"),
			text.New("Mikrofon değişmedi", "The microphone was not changed")}
		change = text.New("Mikrofon bu olur: %s.", "The microphone becomes %s.")
	}
	titles.Done = titles.Done.WithT(target.label())
	plan := &Plan{Titles: titles, Undo: undoYes, Rows: []api.Row{{Label: labelChange, Text: change.WithT(target.label())}}}
	now, err := pactl(ctx, w, c.UID, get)
	if err != nil {
		return nil, problem("Ses sistemine ulaşılamadı.", "The sound system cannot be reached.", err.Error())
	}
	if now = strings.TrimSpace(now); now == target.Name {
		plan.Nothing = text.New("Zaten seçili.", "It is already chosen.")
		return plan, nil
	}
	plan.Do = func(ctx context.Context, _ Tell) (Result, error) {
		_, err := pactl(ctx, w, c.UID, set, target.Name)
		var after string
		if err == nil {
			after, err = pactl(ctx, w, c.UID, get)
		}
		if err == nil && strings.TrimSpace(after) != target.Name {
			err = fmt.Errorf("the default is still %s", strings.TrimSpace(after))
		}
		if err != nil {
			return Result{}, problem("Ses aygıtı değiştirilemedi.", "The sound device could not be changed.", err.Error())
		}
		res := Result{Output: "The default device is " + target.Description + "."}
		if _, err := nodeName(now); err == nil {
			res.Back = back(toolDesktop, "audio_route", map[string]string{"node_id": now})
		}
		return res, nil
	}
	return plan, nil
}

// moods are the two looks of Hale and the automatic choice between them.
var moods = map[string]string{
	"night": "night", "dark": "night", "gece": "night", "koyu": "night", "karanlık": "night",
	"day": "day", "light": "day", "gündüz": "day", "açık": "day", "aydınlık": "day",
	"auto": "auto", "automatic": "auto", "otomatik": "auto",
}

var moodTitles = map[string]text.T{
	"night": text.New("Gece görünümüne geçildi", "The night look is on"),
	"day":   text.New("Gündüz görünümüne geçildi", "The day look is on"),
	"auto":  text.New("Görünüm artık saate göre değişiyor", "The look now follows the time of day"),
}

var themeTitles = Titles{text.New("Görünüm değişecek", "The look will change"), text.New("Görünüm değiştiriliyor", "Changing the look"), text.New("Görünüm değişti: %s", "The look is now %s"),
	text.New("Görünüm değiştirilemedi", "The look could not be changed"), text.New("Görünüm değişmedi", "The look was not changed")}

func themeApply(ctx context.Context, w *World, c Call) (*Plan, error) {
	want := c.Args["scheme"]
	if mood, ok := moods[strings.ToLower(want)]; ok {
		return moodApply(ctx, w, c, mood)
	}
	schemes := func(ctx context.Context) (names []string, now string, err error) {
		out, err := w.Programs.Run(ctx, Program{As: c.UID, Name: "look", Args: []string{"/usr/bin/plasma-apply-colorscheme", "--list-schemes"}})
		if err != nil {
			return nil, "", problem("Görünüm ayarlarına ulaşılamadı.", "The look settings cannot be reached.", err.Error())
		}
		for line := range strings.Lines(out) {
			name, ok := strings.CutPrefix(strings.TrimSpace(line), "* ")
			if !ok {
				continue
			}
			if short, note, noted := strings.Cut(name, " ("); noted && strings.HasSuffix(note, ")") {
				name, now = short, short // the one in use is the only one with a note
			}
			names = append(names, name)
		}
		return names, now, nil
	}
	names, now, err := schemes(ctx)
	if err != nil {
		return nil, err
	}
	plain := func(s string) string {
		return strings.ToLower(strings.NewReplacer(" ", "", "-", "", "_", "").Replace(s))
	}
	i := slices.IndexFunc(names, func(n string) bool { return plain(n) == plain(want) })
	if i < 0 {
		return nil, problem("Bu adda bir görünüm yok.", "There is no look with this name.", "night, day, auto, "+strings.Join(names, ", "))
	}
	name := names[i]
	titles := themeTitles
	titles.Done = titles.Done.WithT(text.Same(name))
	plan := &Plan{Titles: titles, Undo: undoYes,
		Rows: []api.Row{{Label: labelChange, Text: text.New("Programların renkleri değişir.", "The colours of the programs change."), Code: name}}}
	if name == now {
		plan.Nothing = text.New("Zaten bu görünümde.", "It already looks like this.")
		return plan, nil
	}
	plan.Do = func(ctx context.Context, _ Tell) (Result, error) {
		_, err := w.Programs.Run(ctx, Program{As: c.UID, Name: "look", Args: []string{"/usr/bin/plasma-apply-colorscheme", name}})
		if err == nil {
			var after string
			if _, after, err = schemes(ctx); err == nil && after != name {
				err = fmt.Errorf("the scheme is still %s", after)
			}
		}
		if err != nil {
			return Result{}, problem("Görünüm değiştirilemedi.", "The look could not be changed.", err.Error())
		}
		res := Result{Output: "The color scheme is " + name + "."}
		if _, err := schemeName(now); err == nil {
			res.Back = back(toolDesktop, "theme_apply", map[string]string{"scheme": now})
		}
		return res, nil
	}
	return plan, nil
}

// moodApply leaves the change to the session, which also keeps it by the clock.
func moodApply(ctx context.Context, w *World, c Call, mood string) (*Plan, error) {
	target := []string{api.SessionName, api.SessionPath, api.SessionName}
	get := func(ctx context.Context) (string, error) {
		out, err := sessionCall(ctx, w, c.UID, append(append([]string{"get-property"}, target...), "MoodChoice")...)
		return strings.Trim(strings.TrimPrefix(out, "s "), `"`), err
	}
	now, err := get(ctx)
	if err != nil {
		return nil, problem("Görünüm ayarlarına ulaşılamadı.", "The look settings cannot be reached.", err.Error())
	}
	titles := themeTitles
	titles.Done = moodTitles[mood]
	plan := &Plan{Titles: titles, Undo: undoYes, Rows: []api.Row{row(labelChange, "Masaüstünün ve programların renkleri değişir.", "The colours of the desktop and the programs change.")}}
	if now == mood {
		plan.Nothing = text.New("Zaten bu görünümde.", "It already looks like this.")
		return plan, nil
	}
	plan.Do = func(ctx context.Context, _ Tell) (Result, error) {
		_, err := sessionCall(ctx, w, c.UID, append(append([]string{"call"}, target...), "SetMood", "s", mood)...)
		if err == nil {
			var after string
			if after, err = get(ctx); err == nil && after != mood {
				err = fmt.Errorf("the look is still %s", after)
			}
		}
		if err != nil {
			return Result{}, problem("Görünüm değiştirilemedi.", "The look could not be changed.", err.Error())
		}
		res := Result{Output: "The look is " + mood + "."}
		if moods[now] == now {
			res.Back = back(toolDesktop, "theme_apply", map[string]string{"scheme": now})
		}
		return res, nil
	}
	return plan, nil
}
