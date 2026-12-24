package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/system"
	"github.com/Hale-Linux/core/internal/text"
	"github.com/Hale-Linux/core/internal/words"
)

var modeWords = map[string]text.T{
	"locked":     text.New("kilitli, sisteme dokunamaz", "locked, cannot touch the system"),
	"hybrid":     text.New("onayınla çalışıyor, sisteme dokunan her işte sana soruyor", "works with your approval and asks about everything that touches the system"),
	"autonomous": text.New("kendi başına çalışıyor, yalnızca geri alınamayan işleri soruyor", "works on its own and only asks about what cannot be undone"),
}

var howToApprove = text.New("Onay ekranı: Ctrl+Alt+Shift+Esc", "Approval screen: Ctrl+Alt+Shift+Esc")

func (a *App) status(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return misused("hale status ek bir şey almaz.", "hale status takes nothing else.")
	}
	state := State{State: "off", Word: words.Off.In(a.Lang), Detail: a.in("oturum hizmeti çalışmıyor", "the session service is not running")}
	if s, err := a.Session(); err == nil {
		if now, err := s.State(ctx); err == nil {
			state = now
		}
	}
	head := ring(state.State) + " " + a.bold(state.Word)
	if state.Detail != "" {
		head += ", " + state.Detail
	}
	fmt.Fprintln(a.Out, head)
	row := func(tr, en, value string) {
		if value != "" {
			fmt.Fprintf(a.Out, "  %s %s\n", a.dim(pad(a.in(tr, en), 10)), value)
		}
	}
	s, err := a.System()
	if err != nil {
		return err
	}
	mode, err := s.Mode(ctx)
	if err != nil {
		row("Sistem", "System", a.version())
		return err
	}
	if w, ok := modeWords[mode]; ok {
		mode = w.In(a.Lang)
	}
	row("Memo", "Memo", mode)
	if waiting, err := s.Pending(ctx); err == nil {
		for _, p := range waiting {
			row("Bekleyen", "Waiting", p.Title.In(a.Lang)+". "+howToApprove.In(a.Lang))
		}
	}
	row("Sistem", "System", a.version())
	if events, err := s.Events(ctx, 1, 0); err == nil && len(events) > 0 {
		row("Son iş", "Last", events[0].Title.In(a.Lang)+", "+a.when(events[0].Time))
	}
	return nil
}

func (a *App) version() string {
	for line := range strings.Lines(a.Release) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "PRETTY_NAME="); ok {
			return text.Clean(strings.Trim(v, `"'`), 60)
		}
	}
	return ""
}

// events reads the flow: with the assistant's own work where there is a session,
// otherwise what the system did.
func (a *App) events(ctx context.Context, limit int) ([]api.Event, error) {
	if s, err := a.Session(); err == nil {
		if events, err := s.Flow(ctx, limit); err == nil {
			return events, nil
		}
	}
	s, err := a.System()
	if err != nil {
		return nil, err
	}
	return s.Events(ctx, limit, 0)
}

func count(args []string, usual int) (int, error) {
	if len(args) == 0 {
		return usual, nil
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n < 1 || n > 500 || len(args) > 1 {
		return 0, misused("Sayı 1 ile 500 arasında olmalı.", "The number must be between 1 and 500.")
	}
	return n, nil
}

func (a *App) flow(ctx context.Context, args []string) error {
	n, err := count(args, 10)
	if err != nil {
		return err
	}
	events, err := a.events(ctx, n)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		fmt.Fprintln(a.Out, a.in("Henüz bir şey yapılmadı.", "Nothing was done yet."))
		return nil
	}
	day := ""
	for i, e := range events {
		if d := a.day(e.Time); d != day {
			if day != "" {
				fmt.Fprintln(a.Out)
			}
			day = d
			fmt.Fprintln(a.Out, a.bold(d))
		}
		fmt.Fprintf(a.Out, "%4d  %s  %s %s\n", i+1, a.dim(clock(e.Time)), ring(e.State), e.Title.In(a.Lang))
		detail := e.Detail.In(a.Lang)
		switch {
		case e.Undo == api.UndoYes:
			detail = strings.TrimSpace(detail + " " + a.in("Geri almak için: ", "To take it back: ") + "hale undo " + strconv.Itoa(i+1))
		case e.State == api.StateUndone:
			detail = a.in("Geri alındı.", "It was taken back.")
		case e.State == api.StateWaiting:
			detail = strings.TrimSpace(detail + " " + howToApprove.In(a.Lang))
		}
		if detail != "" {
			fmt.Fprintf(a.Out, "               %s\n", a.dim(detail))
		}
	}
	return nil
}

// undoable lists what can be taken back, for the completions of the shell.
func (a *App) undoable(ctx context.Context) error {
	events, err := a.events(ctx, 30)
	for i, e := range events {
		if e.Undo == api.UndoYes {
			fmt.Fprintf(a.Out, "%d\t%s, %s\n", i+1, e.Title.In(a.Lang), a.when(e.Time))
		}
	}
	return err
}

func (a *App) log(ctx context.Context, args []string) error {
	asJSON := false
	var rest []string
	for _, arg := range args {
		if arg == "--json" {
			asJSON = true
		} else {
			rest = append(rest, arg)
		}
	}
	n, err := count(rest, 30)
	if err != nil {
		return err
	}
	s, err := a.System()
	if err != nil {
		return err
	}
	events, err := s.Events(ctx, n, 0)
	if err != nil {
		return err
	}
	for _, e := range events {
		if asJSON {
			raw, err := json.Marshal(e)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.Out, "%s\n", raw)
			continue
		}
		fmt.Fprintf(a.Out, "%s  %-8s %-7s %s.%s  %s\n", time.UnixMilli(e.Time).Format("2006-01-02 15:04:05"), e.State, e.Actor, e.Tool, e.Action, a.dim(e.ID))
		fmt.Fprintf(a.Out, "    %s\n", strings.TrimSuffix(e.Title.In(a.Lang)+". "+e.Detail.In(a.Lang), ". "))
		if e.Asked != nil {
			fmt.Fprintf(a.Out, "    %s %s\n", a.in("Kim istedi:", "Asked by:"), who(*e.Asked))
		}
		if e.Reason != "" {
			fmt.Fprintf(a.Out, "    %s %q\n", a.in("Gerekçe:", "Reason:"), e.Reason)
		}
	}
	return nil
}

func pad(s string, n int) string {
	return s + strings.Repeat(" ", max(n-utf8.RuneCountInString(s), 0))
}

func clock(ms int64) string { return time.UnixMilli(ms).Format("15:04") }

var months = [2][]string{
	{"Ocak", "Şubat", "Mart", "Nisan", "Mayıs", "Haziran", "Temmuz", "Ağustos", "Eylül", "Ekim", "Kasım", "Aralık"},
	{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"},
}

func (a *App) day(ms int64) string {
	t, now := time.UnixMilli(ms), time.Now()
	switch {
	case t.Format(time.DateOnly) == now.Format(time.DateOnly):
		return a.in("Bugün", "Today")
	case t.Format(time.DateOnly) == now.AddDate(0, 0, -1).Format(time.DateOnly):
		return a.in("Dün", "Yesterday")
	}
	names := months[1]
	if a.Lang == "tr" {
		names = months[0]
	}
	date := strconv.Itoa(t.Day()) + " " + names[t.Month()-1]
	if t.Year() != now.Year() {
		date += " " + strconv.Itoa(t.Year())
	}
	return date
}

func (a *App) when(ms int64) string {
	if day := a.day(ms); day != a.in("Bugün", "Today") {
		return strings.ToLower(day[:1]) + day[1:] + " " + clock(ms)
	}
	return clock(ms)
}

// reachable turns "nobody is there" into words, for commands that need a session.
func (a *App) reachable(err error) error {
	if errors.Is(err, system.ErrMissing) {
		return say("Memo’ya ulaşılamadı, oturum hizmeti çalışmıyor.", "Memo cannot be reached, the session service is not running.")
	}
	return err
}

// who names the one that asked.
func who(a api.Asker) string {
	if a.Assistant != "" {
		return a.Assistant + " (" + a.Who + ")"
	}
	return strings.TrimSpace(a.Who + " " + a.Path)
}
