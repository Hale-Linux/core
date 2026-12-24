package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Hale-Linux/core/internal/api"
	"github.com/Hale-Linux/core/internal/text"
)

// see follows what an answer began until it is over.
func (a *App) see(ctx context.Context, s System, answer api.Answer) error {
	if answer.SnapshotID == "" {
		// There was nothing to do, or it was refused at once.
		what := answer.Text
		if answer.Status != api.StatusOK {
			if what.Empty() {
				what = text.New("Olmadı.", "It did not work.")
			}
			return &problem{text: what, code: bad, said: answer.Output, remote: answer.Remote}
		}
		if what.Empty() {
			what = text.New("Zaten öyle, değişen bir şey yok.", "It is already so, nothing has changed.")
		}
		fmt.Fprintln(a.Out, what.In(a.Lang))
		return nil
	}
	var last api.Event
	clear := "" // what takes away the line with the progress
	e, err := s.Follow(ctx, answer.SnapshotID, func(e api.Event) {
		line := e.Title.In(a.Lang)
		if d := e.Detail.In(a.Lang); d != "" {
			line += ". " + d
		}
		if e.State == api.StateWaiting {
			line += " " + howToApprove.In(a.Lang)
		}
		if e.State != last.State || e.Detail != last.Detail {
			fmt.Fprintln(a.Out, clear+ring(e.State)+" "+line)
			clear = ""
		}
		if e.Progress != nil && a.Terminal { // one line that changes in its place
			fmt.Fprint(a.Out, wipe+"  "+a.progress(*e.Progress))
			clear = wipe
		}
		last = e
	})
	fmt.Fprint(a.Out, clear)
	if ctx.Err() != nil {
		// Whoever presses Ctrl+C does not want it any more.
		late, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := s.Cancel(late, answer.SnapshotID); err == nil {
			fmt.Fprintln(a.Err, "\n"+a.in("Vazgeçildi.", "Called off."))
		}
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if e.State != api.StateDone {
		return &problem{code: bad, remote: e.Remote}
	}
	return nil
}

// wipe goes back to the start of a line in a terminal and empties it.
const wipe = "\r\x1b[K"

// progress says how far a download is.
func (a *App) progress(p api.Progress) string {
	part := int(100 * p.Part)
	line := a.in(fmt.Sprintf("%%%d", part), fmt.Sprintf("%d%%", part))
	switch minutes := (p.ETA + 59) / 60; {
	case p.ETA == 0:
	case minutes == 1:
		line += a.in(", bir dakikadan az kaldı", ", less than a minute left")
	default:
		line += a.in(fmt.Sprintf(", yaklaşık %d dakika kaldı", minutes), fmt.Sprintf(", about %d minutes left", minutes))
	}
	return line
}

// confirm asks before something happens. Without a terminal the answer is yes:
// whoever writes a script has thought about it.
func (a *App) confirm(question text.T) bool {
	if !a.Talks {
		return true
	}
	fmt.Fprint(a.Out, question.In(a.Lang)+a.in(" [E/h] ", " [Y/n] "))
	line, err := bufio.NewReader(a.In).ReadString('\n')
	if err != nil {
		return false
	}
	return slices.Contains([]string{"", "e", "evet", "y", "yes"}, strings.ToLower(strings.TrimSpace(line)))
}

func (a *App) undo(ctx context.Context, args []string) error {
	events, err := a.events(ctx, 100)
	if err != nil {
		return err
	}
	var e *api.Event
	switch len(args) {
	case 0:
		if i := slices.IndexFunc(events, func(e api.Event) bool { return e.Undo == api.UndoYes }); i >= 0 {
			e = &events[i]
		} else {
			return say("Geri alınabilecek bir iş yok.", "There is nothing that can be taken back.")
		}
	case 1:
		n, err := strconv.Atoi(args[0])
		if i := slices.IndexFunc(events, func(e api.Event) bool { return strings.EqualFold(e.ID, args[0]) }); i >= 0 {
			e = &events[i]
		} else if err == nil && n >= 1 && n <= len(events) {
			e = &events[n-1]
		} else {
			return misused("Böyle bir iş yok. Numaraları hale flow gösterir.", "There is no such entry. hale flow shows the numbers.")
		}
	default:
		return misused("Bir seferde bir iş geri alınır.", "One thing at a time.")
	}
	if e.Undo != api.UndoYes {
		return say("Bu geri alınamaz: "+e.Title.TR, "This cannot be taken back: "+e.Title.EN)
	}
	if !a.confirm(text.New("%s, %s. Geri alınsın mı?", "%s, %s. Take it back?").WithT(e.Title, text.Same(a.when(e.Time)))) {
		return &problem{code: bad}
	}
	system, err := a.System()
	if err != nil {
		return err
	}
	answer, err := system.Undo(ctx, e.ID)
	if session, sErr := a.Session(); err != nil && sErr == nil { // something of the assistant's own
		answer, err = session.Undo(ctx, e.ID)
	}
	if err != nil {
		return err
	}
	return a.see(ctx, system, answer)
}

func (a *App) mode(ctx context.Context, args []string) error {
	s, err := a.System()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		mode, err := s.Mode(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "%s: %s\n", a.bold(mode), modeWords[mode].In(a.Lang))
		return nil
	}
	names := map[string]string{"kilitli": "locked", "onayla": "hybrid", "serbest": "autonomous", "lock": "locked"}
	want := strings.ToLower(args[0])
	if other, ok := names[want]; ok {
		want = other
	}
	if _, ok := modeWords[want]; !ok || len(args) > 1 {
		return misused("Seçenekler: locked, hybrid, autonomous", "Choices: locked, hybrid, autonomous")
	}
	answer, err := s.SetMode(ctx, want)
	if err != nil {
		return err
	}
	return a.see(ctx, s, answer)
}

func (a *App) lock(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return misused("hale lock ek bir şey almaz.", "hale lock takes nothing else.")
	}
	s, err := a.System()
	if err != nil {
		return err
	}
	if err := s.Lockdown(ctx); err != nil {
		return err
	}
	fmt.Fprintln(a.Out, a.in("Memo kilitlendi, süren işler durduruldu. Açmak için: hale mode hybrid", "Memo is locked and what was running was stopped. To unlock: hale mode hybrid"))
	return nil
}

func (a *App) request(ctx context.Context, args []string, action, reason string) error {
	if len(args) > 0 {
		return misused("Bu komut ek bir şey almaz.", "This command takes nothing else.")
	}
	s, err := a.System()
	if err != nil {
		return err
	}
	answer, err := s.Execute(ctx, api.Request{Tool: "sys_package_env", Action: action, Reason: reason})
	if err != nil {
		return err
	}
	return a.see(ctx, s, answer)
}

func (a *App) update(ctx context.Context, args []string) error {
	return a.request(ctx, args, "bootc_upgrade", "hale update")
}

// prepare is what the timer does. A computer without a network, or a server that is
// down, is nothing to be repaired here: then the unit has done its work. It fails
// only when something is wrong with this computer.
func (a *App) prepare(ctx context.Context) error {
	err := a.fetch(ctx)
	p := (*problem)(nil)
	if !errors.As(err, &p) {
		return err
	}
	if p.said != "" { // nobody else keeps what the program said
		fmt.Fprintln(a.Err, text.Clean(p.said, 2000))
	}
	if !p.remote {
		return err
	}
	if !p.text.Empty() {
		fmt.Fprintln(a.Err, p.text.In(a.Lang))
	}
	return nil
}

// fetch downloads a new version when nobody asked for it, at a good moment. It
// starts with the next restart, and it can be taken back like everything else.
func (a *App) fetch(ctx context.Context) error {
	why, look := a.NotNow(ctx)
	if !look {
		fmt.Fprintln(a.Out, "not now:", why)
		return nil
	}
	s, err := a.System()
	if err != nil {
		return err
	}
	// Mostly there is nothing new, and only looking leaves nothing behind in the flow.
	answer, err := s.Execute(ctx, api.Request{Tool: "sys_package_env", Action: "bootc_check"})
	for err == nil && answer.Status == api.StatusRunning {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
			answer, err = s.Execute(ctx, api.Request{Tool: "sys_package_env", Action: "bootc_check"})
		}
	}
	if err != nil {
		return err
	}
	var found struct {
		Newer *struct{} `json:"available"`
	}
	if answer.Status != api.StatusOK || json.Unmarshal([]byte(answer.Output), &found) != nil || found.Newer == nil {
		return a.see(ctx, s, answer)
	}
	if why != "" { // Hale Center shows it and offers to download it
		fmt.Fprintln(a.Out, "there is a new version, but not now:", why)
		return nil
	}
	return a.request(ctx, nil, "bootc_upgrade", "")
}

func (a *App) rollback(ctx context.Context, args []string) error {
	return a.request(ctx, args, "bootc_rollback", "hale rollback")
}

func (a *App) ask(ctx context.Context, args []string) error {
	question := strings.TrimSpace(strings.Join(args, " "))
	if question == "" {
		return misused("Ne soracağını yaz: hale ask pili ne bitiriyor", "Say what you want to know: hale ask what drains the battery")
	}
	s, err := a.Session()
	if err != nil {
		return a.reachable(err)
	}
	streamed := &strings.Builder{}
	err = s.Ask(ctx, question, func(kind, piece string) {
		switch kind {
		case "onward":
			fmt.Fprintln(a.Out, text.New("Son sohbet açık, yazmaya devam et.", "The last chat is open, go on writing.").In(a.Lang))
		case "step":
			fmt.Fprintln(a.Err, a.dim("· "+piece))
		case "text":
			if piece == "" { // what came so far was only said on the way
				if streamed.Len() > 0 && a.Terminal {
					fmt.Fprint(a.Out, "\n\n")
				}
				streamed.Reset()
				return
			}
			streamed.WriteString(piece)
			if a.Terminal {
				fmt.Fprint(a.Out, piece)
			}
		case "done":
			if !a.Terminal || strings.TrimSpace(streamed.String()) != strings.TrimSpace(piece) {
				if a.Terminal && streamed.Len() > 0 {
					fmt.Fprint(a.Out, "\n\n")
				}
				fmt.Fprint(a.Out, strings.TrimSpace(piece))
			}
			fmt.Fprintln(a.Out)
		}
	})
	return a.reachable(err)
}
