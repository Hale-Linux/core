package action

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/grants"
	"github.com/Hale-Linux/core/internal/text"
)

// What a widget wishes for beyond drawing (CONTRACTS.md, section 8). The person allows
// it once for a widget and a set of wishes. haled asks, keeps the answer and says it to
// the program that runs the widgets, which is the one that enforces it.

const (
	runner   = "/usr/libexec/hale/hale-widgets"
	hostWish = "host:"
	fileWish = "file:"
	confined = "confined" // the runner keeps files, keyboard and network from a widget
)

// private are the wishes for something of the person, in the words of the screen.
var private = map[string]text.T{
	"calendar": text.New("Takvimini okuyabilir. Değiştiremez, internete gönderemez.", "It can read your calendar. It cannot change it or send it over the internet."),
	"tasks":    text.New("Görevlerini okuyabilir. Değiştiremez, internete gönderemez.", "It can read your tasks. It cannot change them or send them over the internet."),
	"media":    text.New("Ne dinlediğini ve izlediğini görebilir.", "It can see what you listen to and watch."),
	"weather":  text.New("Bulunduğun yerin hava durumunu görebilir, yani yaklaşık nerede olduğunu da.", "It can see the weather where you are, and so roughly where that is."),
}

var (
	// The last part begins with a letter, so no number is a name.
	hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])$`)
	// atHome are names that lead to this computer or into the network at home.
	atHome = []string{".local", ".localhost", ".localdomain", ".lan", ".home", ".internal", ".intranet", ".corp", ".private", ".arpa", ".test", ".invalid", ".onion"}
)

func isHost(s string) bool {
	return len(s) <= 253 && hostName.MatchString(s) && !slices.ContainsFunc(atHome, func(end string) bool { return strings.HasSuffix(s, end) })
}

// Sentence says what a wish means, for the approval screen and the list of grants.
func Sentence(wish string) text.T {
	if host, ok := strings.CutPrefix(wish, hostWish); ok {
		return text.New("İnternette yalnızca "+host+" adresine bağlanabilir. Adresin sahibi bağlandığını görür.",
			"It can connect to "+host+" on the internet only. Its owner sees that you connect.")
	}
	return private[wish]
}

func wrongWish(tr, en, output string) *Problem {
	return problem(tr+" Hiçbir şey değişmedi.", en+" Nothing was changed.", widgetAbout+", allows: "+output)
}

// wishesOf reads widget.json: what the widget wishes for, sorted, and its title.
func wishesOf(about string) ([]string, text.T, error) {
	var w struct {
		Title  json.RawMessage `json:"title"`
		Allows json.RawMessage `json:"allows"`
	}
	if err := json.Unmarshal([]byte(about), &w); err != nil {
		return nil, text.T{}, wrongWish("Bu parçanın bilgileri okunamadı.", "What this widget says about itself cannot be read.", err.Error())
	}
	var title text.T
	var one string
	if json.Unmarshal(w.Title, &one) == nil {
		title = text.New(one, one)
	} else {
		_ = json.Unmarshal(w.Title, &title)
	}
	var wishes []string
	if len(w.Allows) > 0 && json.Unmarshal(w.Allows, &wishes) != nil {
		return nil, title, wrongWish("Bu parçanın ne istediği anlaşılmadı.", "It is not clear what this widget wants.", `must be a list such as ["calendar"] or ["host:api.example.org"]`)
	}
	slices.Sort(wishes)
	wishes = slices.Compact(wishes)
	hosts := 0
	for _, wish := range wishes {
		host, net := strings.CutPrefix(wish, hostWish)
		switch {
		case strings.HasPrefix(wish, fileWish):
			return nil, title, wrongWish("Parçalar dosyalarını okuyamaz.", "Widgets cannot read your files.", "file: is not possible. Put what the widget shows into its source, or do without")
		case net && !isHost(host):
			return nil, title, wrongWish("Bu internet adresi kullanılamaz.", "This internet address cannot be used.",
				fmt.Sprintf("%q has to be one full name in small letters, such as host:api.example.org: no number, port, path or wildcard, and nothing in the network at home", text.Clean(wish, 80)))
		case net:
			hosts++
		case private[wish].Empty():
			return nil, title, wrongWish("Bu parça olmayan bir şey istiyor.", "This widget wants something that does not exist.",
				fmt.Sprintf("%q is not known. There are calendar, tasks, media, weather, or one host:NAME", text.Clean(wish, 40)))
		}
	}
	switch {
	case hosts > 1:
		return nil, title, wrongWish("Bir parça yalnızca bir internet adresine bağlanabilir.", "A widget can connect to one internet address only.", "more than one host")
	case hosts == 1 && len(wishes) > 1:
		return nil, title, wrongWish("Bir parça hem internete bağlanıp hem sana ait bilgileri göremez.", "A widget cannot connect to the internet and also see what is yours.", "a host and private data together are not possible")
	}
	return wishes, title, nil
}

// enforced makes sure that the runner of this computer keeps to what the sentences on
// the screen say. As long as it does not say so itself, nobody is asked for anything.
func (w *World) enforced(ctx context.Context, uid uint32, wishes []string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var can struct {
		Enforces []string `json:"enforces"`
	}
	out, err := w.Programs.Run(ctx, Program{As: uid, Name: "widgets", Look: true, Args: []string{runner, "--enforces"}})
	if err == nil {
		err = json.Unmarshal([]byte(out), &can)
	}
	for _, need := range append([]string{confined}, wishes...) {
		if strings.HasPrefix(need, hostWish) {
			need = "host"
		}
		if err != nil || !slices.Contains(can.Enforces, need) {
			return wrongWish("Parçalar bunu bu sürümde henüz yapamıyor.", "Widgets cannot do this in this version yet.", need+" is not enforced on this computer. Leave allows out")
		}
	}
	return nil
}

// permit is what a widget wishes for and what it was allowed so far.
type permit struct {
	uid    uint32
	name   string
	title  text.T
	wishes []string
	had    grants.Grant
	needed bool // the person has to be asked
}

// permit finds out whether the person has to be asked. A widget that is new has no
// grant, whatever is left of an older one with the same name.
func (w *World) permit(ctx context.Context, c Call, wishes []string, title text.T, isNew bool) (permit, error) {
	p := permit{uid: c.UID, name: c.Args["name"], title: title, wishes: wishes}
	if len(wishes) == 0 {
		return p, nil
	}
	if err := w.enforced(ctx, c.UID, wishes); err != nil {
		return p, err
	}
	all, err := w.Grants.All(c.UID)
	if err != nil {
		return p, err
	}
	if !isNew {
		p.had = all[p.name]
	}
	p.needed = !p.had.Covers(wishes)
	return p, nil
}

// keep writes down what the person has just allowed.
func (w *World) keep(p permit) error {
	title := text.New(plainTitle(p.title.TR), plainTitle(p.title.EN))
	return w.Grants.Set(p.uid, p.name, grants.Grant{Allows: p.wishes, Title: title, Time: w.Now().UnixMilli()})
}

// reach says where a widget connects to, each time it changes.
func (p permit) reach() text.T {
	if len(p.wishes) == 1 && strings.HasPrefix(p.wishes[0], hostWish) {
		return Sentence(p.wishes[0])
	}
	return text.T{}
}
