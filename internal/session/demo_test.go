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
