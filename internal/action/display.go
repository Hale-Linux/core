package action

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/text"
)

// screen is a display as kscreen-doctor describes it.
type screen struct {
	Name      string  `json:"name"`
	Enabled   bool    `json:"enabled"`
	Connected bool    `json:"connected"`
	Priority  int     `json:"priority"`
	Mode      string  `json:"currentModeId"`
	Scale     float64 `json:"scale"`
	HDR       *bool   `json:"hdr"`       // missing when the display cannot do it
	VRR       *int    `json:"vrrPolicy"` // missing when the display cannot do it
	Modes     []struct {
		ID   string  `json:"id"`
		Rate float64 `json:"refreshRate"`
		Size struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"size"`
	} `json:"modes"`
}

var vrrNames = []string{"never", "always", "automatic"}

// mode writes a mode the way people ask for it.
func (s *screen) mode(id string) string {
	for _, m := range s.Modes {
		if m.ID == id {
			return fmt.Sprintf("%dx%d@%s", m.Size.Width, m.Size.Height, strconv.FormatFloat(math.Round(m.Rate*1000)/1000, 'f', -1, 64))
		}
	}
	return ""
}

// find looks for the mode that is meant: the nearest rate, or the fastest one if
// none was named.
func (s *screen) find(want string) string {
	size, rateText, named := strings.Cut(want, "@")
	rate, _ := strconv.ParseFloat(rateText, 64)
	best, bestRate := "", 0.0
	for _, m := range s.Modes {
		if fmt.Sprintf("%dx%d", m.Size.Width, m.Size.Height) != size {
			continue
		}
		if named && math.Abs(m.Rate-rate) > 1 {
			continue
		}
		if best == "" || (named && math.Abs(m.Rate-rate) < math.Abs(bestRate-rate)) || (!named && m.Rate > bestRate) {
			best, bestRate = m.ID, m.Rate
		}
	}
	return best
}

func screens(ctx context.Context, w *World, uid uint32) ([]screen, error) {
	out, err := w.Programs.Run(ctx, Program{As: uid, Name: "display", Args: []string{"/usr/bin/kscreen-doctor", "--json"}})
	var got struct {
		Outputs []screen `json:"outputs"`
	}
	if err == nil {
		// Notes from libraries may come before the answer.
		if i := strings.IndexByte(out, '{'); i >= 0 {
			err = json.Unmarshal([]byte(out[i:]), &got)
		} else {
			err = fmt.Errorf("no answer from kscreen-doctor: %s", out)
		}
	}
	if err != nil {
		return nil, problem("Ekran ayarlarına ulaşılamadı.", "The display settings cannot be reached.", err.Error())
	}
	return slices.DeleteFunc(got.Outputs, func(s screen) bool { return !s.Connected || !s.Enabled }), nil
}

// describeScreens tells the assistant what there is to choose from.
func describeScreens(all []screen) string {
	var b strings.Builder
	for _, s := range all {
		fmt.Fprintf(&b, "%s: %s, scale %g", s.Name, s.mode(s.Mode), s.Scale)
		if s.HDR != nil {
			fmt.Fprintf(&b, ", hdr %t", *s.HDR)
		}
		if s.VRR != nil && *s.VRR >= 0 && *s.VRR < len(vrrNames) {
			fmt.Fprintf(&b, ", vrr %s", vrrNames[*s.VRR])
		}
		b.WriteString("; modes:")
		seen := map[string]bool{}
		for _, m := range s.Modes {
			name := fmt.Sprintf("%dx%d@%.0f", m.Size.Width, m.Size.Height, m.Rate)
			if !seen[name] && len(seen) < 40 {
				seen[name] = true
				b.WriteString(" " + name)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func displaySet(ctx context.Context, w *World, c Call) (*Plan, error) {
	if c.Args["mode"]+c.Args["scale"]+c.Args["hdr"]+c.Args["vrr"] == "" {
		return nil, bad("display_set needs at least one of mode, scale, hdr and vrr")
	}
	all, err := screens(ctx, w, c.UID)
	if err != nil {
		return nil, err
	}
	var s *screen
	for i := range all {
		if name := c.Args["output"]; strings.EqualFold(all[i].Name, name) || (name == "" && (s == nil || all[i].Priority < s.Priority)) {
			s = &all[i]
		}
	}
	if s == nil {
		return nil, problem("Böyle bir ekran bağlı değil.", "There is no such display.", describeScreens(all))
	}
	prefix := "output." + s.Name + "."
	args := []string{"/usr/bin/kscreen-doctor"}
	want := map[string]string{"output": s.Name}
	before := map[string]string{"output": s.Name}
	var tr, en []string
	add := func(key, value, old, option, sayTR, sayEN string) {
		if value == old {
			return
		}
		want[key], before[key] = value, old
		args = append(args, prefix+option)
		tr, en = append(tr, sayTR), append(en, sayEN)
	}
	if m := c.Args["mode"]; m != "" {
		id := s.find(m)
		if id == "" {
			return nil, problem("Ekran bu çözünürlüğü desteklemiyor.", "The display does not support this resolution.", describeScreens(all))
		}
		name := s.mode(id)
		size, rate, _ := strings.Cut(name, "@")
		hz, _ := strconv.ParseFloat(rate, 64)
		add("mode", name, s.mode(s.Mode), "mode."+id, fmt.Sprintf("çözünürlük %s, %.0f Hz", size, hz), fmt.Sprintf("resolution %s at %.0f Hz", size, hz))
	}
	if v := c.Args["scale"]; v != "" {
		f, _ := strconv.ParseFloat(v, 64)
		add("scale", v, strconv.FormatFloat(s.Scale, 'f', -1, 64), "scale."+v, fmt.Sprintf("ölçek %%%.0f", f*100), fmt.Sprintf("scale %.0f%%", f*100))
	}
	if v := c.Args["hdr"]; v != "" {
		if s.HDR == nil {
			return nil, problem("Bu ekran HDR desteklemiyor.", "This display does not support HDR.", describeScreens(all))
		}
		option, sayTR, sayEN := "hdrAndWcg.disable", "HDR kapalı", "HDR off"
		if v == "true" {
			option, sayTR, sayEN = "hdrAndWcg.enable", "HDR açık", "HDR on"
		}
		add("hdr", v, strconv.FormatBool(*s.HDR), option, sayTR, sayEN)
	}
	if v := c.Args["vrr"]; v != "" {
		if s.VRR == nil || *s.VRR < 0 || *s.VRR >= len(vrrNames) {
			return nil, problem("Bu ekran değişken yenileme hızını desteklemiyor.", "This display does not support a variable refresh rate.", describeScreens(all))
		}
		say := map[string]text.T{"never": text.New("değişken yenileme kapalı", "variable refresh off"), "always": text.New("değişken yenileme hep açık", "variable refresh always on"),
			"automatic": text.New("değişken yenileme otomatik", "variable refresh automatic")}[v]
		add("vrr", v, vrrNames[*s.VRR], "vrrpolicy."+v, say.TR, say.EN)
	}
	change := text.New(strings.Join(tr, ", "), strings.Join(en, ", "))
	plan := &Plan{Undo: undoYes,
		Titles: Titles{text.New("Ekran ayarı değişecek", "The display setting will change"), text.New("Ekran ayarlanıyor", "Adjusting the display"), text.New("Ekran ayarlandı", "The display was adjusted"),
			text.New("Ekran ayarlanamadı", "The display could not be adjusted"), text.New("Ekran ayarı değişmedi", "The display setting was not changed")},
		Rows: []api.Row{{Label: labelChange, Text: text.New("%s ekranı: %s.", "Display %s: %s.").WithT(text.Same(s.Name), change)},
			row(labelHappens, "Ekran bir an kararabilir.", "The screen may go dark for a moment.")}}
	if len(tr) == 0 {
		plan.Nothing = text.New("Zaten bu ayarda.", "It is already set like this.")
		return plan, nil
	}
	plan.Do = func(ctx context.Context, _ func(text.T)) (Result, error) {
		out, err := w.Programs.Run(ctx, Program{As: c.UID, Name: "display", Args: args, Merge: true})
		if err != nil {
			return Result{}, problem("Ekran ayarlanamadı.", "The display could not be adjusted.", err.Error())
		}
		// The program reports success even when it changed nothing, so look again.
		if !pause(ctx, w.Settle/2) {
			return Result{}, ctx.Err()
		}
		now, err := screens(ctx, w, c.UID)
		if err != nil {
			return Result{}, err
		}
		i := slices.IndexFunc(now, func(o screen) bool { return o.Name == s.Name })
		if i < 0 || !now[i].is(want) {
			return Result{}, problem("Ekran yeni ayarı kabul etmedi.", "The display did not accept the new setting.", out+"\n"+describeScreens(now))
		}
		return Result{Output: describeScreens(now[i : i+1]), Detail: text.New("%s ekranı: %s.", "Display %s: %s.").WithT(text.Same(s.Name), change),
			Back: back(toolDesktop, "display_set", before)}, nil
	}
	return plan, nil
}

// is reports whether a display has all the wanted settings.
func (s *screen) is(want map[string]string) bool {
	if m := want["mode"]; m != "" && s.mode(s.Mode) != m {
		return false
	}
	if v := want["scale"]; v != "" {
		if f, _ := strconv.ParseFloat(v, 64); math.Abs(s.Scale-f) > 0.01 {
			return false
		}
	}
	if v := want["hdr"]; v != "" && (s.HDR == nil || strconv.FormatBool(*s.HDR) != v) {
		return false
	}
	if v := want["vrr"]; v != "" && (s.VRR == nil || *s.VRR < 0 || *s.VRR >= len(vrrNames) || vrrNames[*s.VRR] != v) {
		return false
	}
	return true
}
