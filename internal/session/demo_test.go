package session

import (
	"errors"
	"testing"
	"time"

	"github.com/Hale-Linux/core/internal/api"
)

// The shipped scenario has chats to change between, and a question goes into the
// one that was chosen.
func TestDemoChats(t *testing.T) {
	for _, lang := range []string{"tr", "en"} {
		s, err := LoadScript("../../demo/story.json")
		if err != nil {
			t.Fatal(err)
		}
		s.Start = ""
		out := &desk{}
		d := NewDemo(s, lang, 0, "done", out)
		chats, err := d.Chats(10)
		if err != nil || len(chats) != 2 || chats[0].Title == "" || chats[0].Time <= chats[1].Time {
			t.Fatalf("%+v, %v", chats, err)
		}
		id, err := d.AskIn(chats[1].ID, "peki ya klavye ışığı", nil)
		if err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(5 * time.Second); !out.ended(id); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the scene does not end")
			}
		}
		h, err := d.History(chats[1].ID)
		if err != nil || len(h.Messages) != 4 || h.Messages[2].Text != "peki ya klavye ışığı" || h.Messages[3].From != api.FromMemo || h.Messages[3].Text == "" {
			t.Errorf("%+v, %v", h, err)
		}
		if now, _ := d.Chats(10); len(now) != 2 || now[0].ID != chats[1].ID || !now[0].Current || d.View().Chat != chats[1].ID {
			t.Errorf("%+v", now)
		}
		if err := d.DeleteChat(chats[1].ID); err != nil || d.View().Chat != "" {
			t.Error(err)
		}
		if _, err := d.History(chats[1].ID); !errors.Is(err, ErrUnknown) {
			t.Error(err)
		}
	}
}

// The scenario has other assistants too, and one that somebody has to sign in to.
func TestDemoAssistants(t *testing.T) {
	s, err := LoadScript("../../demo/story.json")
	if err != nil {
		t.Fatal(err)
	}
	s.Start = ""
	d := NewDemo(s, "tr", 0, "", &desk{})
	if err := d.SetAssistant("codex"); !errors.Is(err, ErrNotReady) {
		t.Errorf("got %v", err)
	}
	if err := errors.Join(d.PrepareAssistant("codex"), d.SetAssistant("codex")); err != nil {
		t.Fatal(err)
	}
	if got := drawn(d.View().Assistants); got != "memo ready, claude-code ready, codex ready main" {
		t.Errorf("got %s", got)
	}
	if _, err := d.AskIn("", "bir", nil); err != nil || d.Current().Assistant != "codex" {
		t.Errorf("%+v, %v", d.Current(), err)
	}
	if _, err := d.AskWith("claude-code", "iki", nil); err != nil || d.Current().Assistant != "claude-code" {
		t.Errorf("%+v, %v", d.Current(), err)
	}
	if _, err := d.AskIn("demo-trip", "üç", nil); err != nil || d.Current().Assistant != "memo" {
		t.Errorf("%+v, %v", d.Current(), err)
	}
	if err := d.SetAssistant("nobody"); !errors.Is(err, ErrUnknown) {
		t.Errorf("got %v", err)
	}
}
