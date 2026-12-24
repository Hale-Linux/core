package action

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/policy"
	"github.com/Hale-Linux/core/internal/text"
)

// Giving a widget what it wishes for, and taking it back.
var permits = []*Def{
	{Tool: toolDesktop, Name: "design_widget_allow", Tier: policy.Session, Asks: true, Lane: "look", Before: allowTitles(text.T{}), Args: []Arg{widgetArg}, Plan: widgetAllow},
	{Tool: toolDesktop, Name: "design_widget_revoke", Tier: policy.Session, Lane: "look", Before: revokeTitles(text.T{}), Args: []Arg{widgetArg}, Plan: widgetRevoke},
}

// rows are what the person reads before they allow it.
func (p permit) rows() []api.Row {
	label := text.New("Ne yapabilecek", "What it may do")
	if len(p.had.Allows) > 0 {
		label = text.New("Yeni istediği", "What it wants now")
	}
	var before, now []api.Row
	for _, wish := range p.wishes {
		row := api.Row{Label: label, Text: Sentence(wish)}
		if host, ok := strings.CutPrefix(wish, hostWish); ok {
			row.Code = whole(host)
		}
		if p.had.Covers([]string{wish}) {
			row.Label = text.New("Daha önce izin verdiğin", "What you allowed before")
			before = append(before, row)
		} else {
			now = append(now, row)
		}
	}
	return append(append(now, before...),
		api.Row{Label: text.New("Ne yapamaz", "What it cannot do"), Text: text.New("Dosyalarını, parolalarını ve yazdıklarını göremez.", "It cannot see your files, your passwords or what you type.")},
		api.Row{Label: text.New("Ne zamana kadar", "For how long"),
			Text: text.New("İzin, parça masaüstünden kalkana kadar sürer. Hale Merkezi’nden geri alabilirsin.", "This lasts until it is taken off the desktop. You can take it back in Hale Merkezi.")})
}

func titled(title, with, without text.T) text.T {
	tr, en := plainTitle(title.TR), plainTitle(title.EN)
	if tr == "" || en == "" {
		return without
	}
	return text.New("“"+tr+"” "+with.TR, "“"+en+"” "+with.EN)
}

func allowTitles(title text.T) Titles {
	return Titles{
		Will:    titled(title, text.New("istediği izni alacak", "will get the permission it wants"), text.New("Bir parça istediği izni alacak", "A widget will get the permission it wants")),
		Doing:   text.New("Bir parçanın izni hazırlanıyor", "Preparing a permission for a widget"),
		Done:    titled(title, text.New("istediği izni aldı", "got the permission it wants"), text.New("Bir parça istediği izni aldı", "A widget got the permission it wants")),
		Failed:  text.New("Bir parçaya izin verilemedi", "A widget could not get its permission"),
		Refused: text.New("Bir parçaya izin verilmedi", "A widget did not get its permission"),
	}
}

func revokeTitles(title text.T) Titles {
	return Titles{
		Will:    titled(title, text.New("iznini kaybedecek", "will lose its permission"), text.New("Bir parça iznini kaybedecek", "A widget will lose its permission")),
		Doing:   text.New("Bir parçanın izni geri alınıyor", "Taking a permission back"),
		Done:    titled(title, text.New("artık izinli değil", "has no permission any more"), text.New("Bir parça artık izinli değil", "A widget has no permission any more")),
		Failed:  text.New("Bir parçanın izni geri alınamadı", "A permission could not be taken back"),
		Refused: text.New("Bir parçanın izni geri alınmadı", "A permission was not taken back"),
	}
}

// widgetAllow asks for a widget that is there without its grant, such as after an undo.
func widgetAllow(ctx context.Context, w *World, c Call) (*Plan, error) {
	unread := text.New("Bu parça okunamadı.", "It cannot be read.")
	out, err := w.design(ctx, c.UID, "", "widget", "show", c.Args["name"])
	if err != nil {
		return nil, &Problem{Text: unread, Output: strings.TrimSpace(out + "\n" + err.Error())}
	}
	var shown struct {
		Files map[string]json.RawMessage `json:"files"`
	}
	var about string
	if json.Unmarshal([]byte(out), &shown) != nil || json.Unmarshal(shown.Files[widgetAbout], &about) != nil {
		return nil, &Problem{Text: unread, Output: "hale-design did not show " + widgetAbout}
	}
	wishes, title, err := wishesOf(about)
	if err != nil {
		return nil, err
	}
	p, err := w.permit(ctx, c, wishes, title, false)
	if err != nil {
		return nil, err
	}
	plan := &Plan{Titles: allowTitles(title), Undo: undoYes, Rows: p.rows()}
	if !p.needed {
		plan.Nothing = text.New("Başka bir izin gerekmiyor.", "It needs no other permission.")
		return plan, nil
	}
	plan.Do = func(context.Context, Tell) (Result, error) {
		if err := w.keep(p); err != nil {
			return Result{}, err
		}
		return Result{Output: "allowed: " + strings.Join(p.wishes, ", "), Detail: p.reach(), Back: back(toolDesktop, "design_widget_revoke", map[string]string{"name": p.name})}, nil
	}
	return plan, nil
}

func widgetRevoke(_ context.Context, w *World, c Call) (*Plan, error) {
	all, err := w.Grants.All(c.UID)
	if err != nil {
		return nil, err
	}
	name := c.Args["name"]
	had, ok := all[name]
	plan := &Plan{Titles: revokeTitles(had.Title), Less: true, Undo: undoNo,
		Rows: []api.Row{{Label: labelHappens, Text: text.New("Parça masaüstünde kalır, ama izin istediği şeye artık ulaşamaz.", "The widget stays on the desktop, but no longer reaches what it had permission for.")}}}
	if !ok {
		plan.Nothing = text.New("Zaten bir izni yok.", "It has no permission anyway.")
		return plan, nil
	}
	plan.Do = func(context.Context, Tell) (Result, error) {
		return Result{Output: "revoked"}, w.Grants.Drop(c.UID, name)
	}
	return plan, nil
}
