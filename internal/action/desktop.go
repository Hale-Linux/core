package action

import (
	"context"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

const toolDesktop = "sys_kde_control"

// Screen, sound, power, look and windows. All of it happens in the session of
// the person who asked, with that person's rights.
var desktop = []*Def{
	{Tool: toolDesktop, Name: "display_set", Tier: policy.Session, Lane: "display", Plan: displaySet, Need: []string{"mode", "scale", "hdr", "vrr"}, Args: []Arg{
		{Name: "output", Check: outputName}, {Name: "mode", Check: displayMode}, {Name: "scale", Check: scale}, {Name: "hdr", Check: yesNo}, {Name: "vrr", Check: vrr}}},
	{Tool: toolDesktop, Name: "audio_route", Tier: policy.Session, Lane: "sound", Args: []Arg{{Name: "node_id", Check: nodeName}}, Plan: soundRoute},
	{Tool: toolDesktop, Name: "power_profile", Tier: policy.Session, Lane: "power", Args: []Arg{{Name: "profile", Required: true, Check: oneOf("power-saver", "balanced", "performance")}}, Plan: powerProfile},
	{Tool: toolDesktop, Name: "theme_apply", Tier: policy.Session, Lane: "look", Args: []Arg{{Name: "scheme", Required: true, Check: schemeName}}, Plan: themeApply},
	{Tool: toolDesktop, Name: "kwin_tile", Tier: policy.Session, Lane: "windows", Args: []Arg{{Name: "layout", Required: true, Check: layoutName}}, Plan: arrangeWindows},
}

var powerNames = map[string]struct{ will, done text.T }{
	"power-saver": {text.New("Güç tasarrufu açılacak", "Power saving will be turned on"), text.New("Güç tasarrufu açıldı", "Power saving is on")},
	"balanced":    {text.New("Dengeli güç kipine geçilecek", "The balanced power mode will be turned on"), text.New("Dengeli güç kipine geçildi", "The balanced power mode is on")},
	"performance": {text.New("Yüksek başarım kipi açılacak", "The performance mode will be turned on"), text.New("Yüksek başarım kipi açıldı", "The performance mode is on")},
}

var powerHappens = map[string]text.T{
	"power-saver": text.New("Pil daha uzun gider, bilgisayar biraz yavaşlar.", "The battery lasts longer and the computer slows down a little."),
	"balanced":    text.New("Hız gerektiğinde artar, boşta güç harcanmaz.", "Speed goes up when needed, little power is used at rest."),
	"performance": text.New("Bilgisayar hızlanır. Fan daha çok çalışır, pil daha çabuk biter.", "The computer gets faster, the fan busier and the battery empties sooner."),
}

func powerProfile(ctx context.Context, w *World, c Call) (*Plan, error) {
	want := c.Args["profile"]
	now, choices, err := w.Power.Profile(ctx)
	if err != nil {
		return nil, problem("Güç ayarına ulaşılamadı.", "The power setting cannot be reached.", err.Error())
	}
	names := powerNames[want]
	plan := &Plan{Undo: undoYes, Titles: Titles{Will: names.will, Doing: text.New("Güç ayarı değiştiriliyor", "Changing the power mode"), Done: names.done,
		Failed: text.New("Güç ayarı değiştirilemedi", "The power mode could not be changed"), Refused: text.New("Güç ayarı değişmedi", "The power mode was not changed")},
		Rows: []api.Row{{Label: labelHappens, Text: powerHappens[want]}}}
	if now == want {
		plan.Nothing = text.New("Zaten bu kipte.", "It is already in this mode.")
		return plan, nil
	}
	if !contains(choices, want) {
		return nil, problem("Bu bilgisayarda böyle bir güç kipi yok.", "This computer does not have this power mode.", "modes: "+strings.Join(choices, ", "))
	}
	plan.Do = func(ctx context.Context, _ func(text.T)) (Result, error) {
		if err := w.Power.SetProfile(ctx, want); err != nil {
			return Result{}, problem("Güç ayarı değiştirilemedi.", "The power mode could not be changed.", err.Error())
		}
		if got, _, err := w.Power.Profile(ctx); err != nil || got != want {
			return Result{}, problem("Güç ayarı değişmedi.", "The power mode did not change.", "it is "+got)
		}
		return Result{Output: "The power profile is " + want + ", it was " + now + ".", Detail: powerHappens[want],
			Back: back(toolDesktop, "power_profile", map[string]string{"profile": now})}, nil
	}
	return plan, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// layouts are what a person may call an arrangement of windows, and the shortcut
// of the window manager or the script of ours that does it.
var layouts = map[string]struct {
	shortcut, script string
	name             text.T
}{
	"left":         {shortcut: "Window Quick Tile Left", name: text.New("Pencere sola yaslandı", "The window was put on the left")},
	"right":        {shortcut: "Window Quick Tile Right", name: text.New("Pencere sağa yaslandı", "The window was put on the right")},
	"top":          {shortcut: "Window Quick Tile Top", name: text.New("Pencere üst yarıya yerleşti", "The window was put on the upper half")},
	"bottom":       {shortcut: "Window Quick Tile Bottom", name: text.New("Pencere alt yarıya yerleşti", "The window was put on the lower half")},
	"top-left":     {shortcut: "Window Quick Tile Top Left", name: text.New("Pencere sol üste yerleşti", "The window was put in the upper left")},
	"top-right":    {shortcut: "Window Quick Tile Top Right", name: text.New("Pencere sağ üste yerleşti", "The window was put in the upper right")},
	"bottom-left":  {shortcut: "Window Quick Tile Bottom Left", name: text.New("Pencere sol alta yerleşti", "The window was put in the lower left")},
	"bottom-right": {shortcut: "Window Quick Tile Bottom Right", name: text.New("Pencere sağ alta yerleşti", "The window was put in the lower right")},
	"maximize":     {shortcut: "Window Maximize", name: text.New("Pencere büyütüldü", "The window was maximized")},
	"center":       {shortcut: "Window Move Center", name: text.New("Pencere ortaya alındı", "The window was centered")},
	"columns":      {script: "columns", name: text.New("Pencereler yan yana dizildi", "The windows are side by side")},
	"grid":         {script: "grid", name: text.New("Pencereler ızgara gibi dizildi", "The windows are in a grid")},
}

var layoutAliases = map[string]string{
	"half-left": "left", "left-half": "left", "sol": "left", "half-right": "right", "right-half": "right", "sağ": "right",
	"side-by-side": "columns", "split": "columns", "vertical": "columns", "yan yana": "columns", "columns-2": "columns", "tile": "grid", "tiles": "grid",
	"tiled": "grid", "quarters": "grid", "ızgara": "grid", "full": "maximize", "fullscreen": "maximize", "centre": "center",
}

func layoutName(s string) (string, error) {
	s = strings.ToLower(strings.ReplaceAll(s, "_", "-"))
	if other, ok := layoutAliases[s]; ok {
		s = other
	}
	known := make([]string, 0, len(layouts))
	for name := range layouts {
		known = append(known, name)
	}
	return oneOf(sorted(known)...)(s)
}

// sessionCall calls something on the person's own bus.
func sessionCall(ctx context.Context, w *World, uid uint32, args ...string) (string, error) {
	out, err := w.Programs.Run(ctx, Program{As: uid, Look: true, Args: append([]string{"/usr/bin/busctl", "--user", "--timeout=10"}, args...)})
	return strings.TrimSpace(out), err
}

func arrangeWindows(_ context.Context, w *World, c Call) (*Plan, error) {
	l := layouts[c.Args["layout"]]
	return &Plan{Undo: undoNil,
		Titles: Titles{Will: text.New("Pencereler dizilecek", "Windows will be arranged"), Doing: text.New("Pencereler diziliyor", "Arranging windows"), Done: l.name,
			Failed: text.New("Pencereler dizilemedi", "The windows could not be arranged"), Refused: text.New("Pencereler dizilmedi", "The windows were not arranged")},
		Rows: []api.Row{row(labelChange, "Açık pencerelerin yeri ve boyutu değişir.", "Open windows move and change their size.")},
		Do: func(ctx context.Context, _ func(text.T)) (Result, error) {
			var err error
			if l.shortcut != "" {
				_, err = sessionCall(ctx, w, c.UID, "call", "org.kde.kglobalaccel", "/component/kwin", "org.kde.kglobalaccel.Component", "invokeShortcut", "s", l.shortcut)
			} else {
				err = runScript(ctx, w, c.UID, l.script)
			}
			if err != nil {
				return Result{}, problem("Pencere yöneticisine ulaşılamadı.", "The window manager cannot be reached.", err.Error())
			}
			return Result{Output: "Done: " + c.Args["layout"]}, nil
		}}, nil
}

// runScript has the window manager run one of our scripts once.
func runScript(ctx context.Context, w *World, uid uint32, name string) error {
	const service, path, iface = "org.kde.KWin", "/Scripting", "org.kde.kwin.Scripting"
	plugin := "hale-" + name
	unload := func() {
		_, _ = sessionCall(ctx, w, uid, "call", service, path, iface, "unloadScript", "s", plugin)
	}
	unload() // a leftover would keep the new one from loading
	out, err := sessionCall(ctx, w, uid, "call", service, path, iface, "loadScript", "ss", "/usr/share/hale/kwin/"+name+".js", plugin)
	if err != nil {
		return err
	}
	number := strings.TrimPrefix(out, "i ")
	if number == "" || strings.Trim(number, "0123456789") != "" {
		return &ExitError{Text: "the script was not accepted: " + out}
	}
	defer unload()
	if _, err := sessionCall(ctx, w, uid, "call", service, path+"/Script"+number, "org.kde.kwin.Script", "run"); err != nil {
		return err
	}
	pause(ctx, min(w.Settle, 300*time.Millisecond))
	return nil
}
