package action

import (
	"context"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

// control has the actions about Hale itself.
var control = []*Def{
	{Tool: "hale", Name: "mode", Tier: policy.Session, Internal: true, Lane: "mode",
		Args: []Arg{{Name: "mode", Required: true, Check: oneOf("locked", "hybrid", "autonomous")}}, Plan: modeChange},
}

var modes = map[policy.Mode]struct {
	titles  Titles
	happens text.T
}{
	policy.Locked: {Titles{text.New("Yardımcı kilitlenecek", "The assistant will be locked"), text.New("Yardımcı kilitleniyor", "Locking the assistant"), text.New("Yardımcı kilitlendi", "The assistant is locked"),
		text.New("Yardımcı kilitlenemedi", "The assistant could not be locked"), text.New("Yardımcı kilitlenmedi", "The assistant was not locked")},
		text.New("Sisteme dokunan hiçbir işi yapamaz, geri kalan her değişikliği sorar.", "It cannot do anything that touches the system and asks about every other change.")},
	policy.Hybrid: {Titles{text.New("Yardımcı onayınla çalışacak", "The assistant will work with your approval"), text.New("Yardımcının yetkisi değişiyor", "Changing what the assistant may do"),
		text.New("Yardımcı onayınla çalışıyor", "The assistant works with your approval"), text.New("Yardımcının yetkisi değiştirilemedi", "What the assistant may do could not be changed"),
		text.New("Yardımcının yetkisi değişmedi", "What the assistant may do was not changed")},
		text.New("Uygulama, ses ve ekran işlerini kendi yapar. Sisteme dokunan her işte sana sorar.", "It handles apps, sound and display on its own and asks about everything that touches the system.")},
	policy.Autonomous: {Titles{text.New("Yardımcı sana sormadan çalışacak", "The assistant will work without asking"), text.New("Yardımcının yetkisi değişiyor", "Changing what the assistant may do"),
		text.New("Yardımcı artık sana sormadan çalışıyor", "The assistant now works without asking"), text.New("Yardımcının yetkisi değiştirilemedi", "What the assistant may do could not be changed"),
		text.New("Yardımcının yetkisi değişmedi", "What the assistant may do was not changed")},
		text.New("Hizmetleri, güvenlik duvarını ve sistemi sana sormadan değiştirir. Yalnızca geri alınamayan işleri sorar.", "It changes services, the firewall and the system without asking. It only asks about what cannot be undone.")},
}

// modeChange raises the mode only with the password, whatever the mode is now.
func modeChange(_ context.Context, w *World, c Call) (*Plan, error) {
	now, want := w.Policy.Mode(), policy.Mode(c.Args["mode"])
	m := modes[want]
	plan := &Plan{Titles: m.titles, Undo: undoYes, Rows: []api.Row{{Label: labelHappens, Text: m.happens}}}
	if now == want {
		plan.Nothing = text.New("Zaten öyle.", "It is already so.")
		return plan, nil
	}
	if now.Raises(want) {
		plan.Tier, plan.Always = policy.Critical, true
	}
	plan.Do = func(context.Context, func(text.T)) (Result, error) {
		if err := w.SetMode(want); err != nil {
			return Result{}, problem("Ayar kaydedilemedi.", "The setting could not be saved.", err.Error())
		}
		return Result{Output: "The mode is " + string(want) + ".", Detail: m.happens, Back: back("hale", "mode", map[string]string{"mode": string(now)})}, nil
	}
	return plan, nil
}
