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
	policy.Locked: {Titles{text.New("Memo kilitlenecek", "Memo will be locked"), text.New("Memo kilitleniyor", "Locking Memo"), text.New("Memo kilitlendi", "Memo is locked"),
		text.New("Memo kilitlenemedi", "Memo could not be locked"), text.New("Memo kilitlenmedi", "Memo was not locked")},
		text.New("Sisteme dokunan hiçbir işi yapamaz, geri kalan her değişikliği sorar.", "It cannot do anything that touches the system and asks about every other change.")},
	policy.Hybrid: {Titles{text.New("Memo onayınla çalışacak", "Memo will work with your approval"), text.New("Memo’nun yetkisi değişiyor", "Changing what Memo may do"),
		text.New("Memo onayınla çalışıyor", "Memo works with your approval"), text.New("Memo’nun yetkisi değiştirilemedi", "What Memo may do could not be changed"),
		text.New("Memo’nun yetkisi değişmedi", "What Memo may do was not changed")},
		text.New("Uygulama, ses ve ekran işlerini kendi yapar. Sisteme dokunan her işte sana sorar.", "It handles apps, sound and display on its own and asks about everything that touches the system.")},
	policy.Autonomous: {Titles{text.New("Memo sana sormadan çalışacak", "Memo will work without asking"), text.New("Memo’nun yetkisi değişiyor", "Changing what Memo may do"),
		text.New("Memo artık sana sormadan çalışıyor", "Memo now works without asking"), text.New("Memo’nun yetkisi değiştirilemedi", "What Memo may do could not be changed"),
		text.New("Memo’nun yetkisi değişmedi", "What Memo may do was not changed")},
		text.New("Hizmetleri, güvenlik duvarını ve sistemi sana sormadan değiştirir. Yalnızca geri alınamayan işleri sorar.", "It changes services, the firewall and the system without asking. It only asks about what cannot be undone.")},
}

// Unsaved is said when a stricter mode is in force that could not be written down.
var Unsaved = text.New("Şu an geçerli ama kaydedilemedi, Hale denemeyi sürdürüyor. O zamana kadar bilgisayar yeniden açılırsa eski ayar geri gelir.",
	"It is in force but could not be saved, and Hale keeps trying. If the computer restarts before that, the old setting is back.")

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
	plan.Do = func(context.Context, Tell) (Result, error) {
		res := Result{Output: "The mode is " + string(want) + ".", Detail: m.happens, Back: back("hale", "mode", map[string]string{"mode": string(now)})}
		if err := w.SetMode(want); err != nil {
			if w.Policy.Mode() != want {
				return Result{}, problem("Ayar kaydedilemedi, eskisi geçerli.", "The setting could not be saved. The old one stays in force.", err.Error())
			}
			res.Detail, res.Output = Unsaved, res.Output+" It could not be saved yet: "+err.Error()
		}
		return res, nil
	}
	return plan, nil
}
