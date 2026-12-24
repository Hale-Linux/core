package session

import (
	"github.com/godbus/dbus/v5"

	"github.com/Hale-Linux/core/internal/api"
)

// The chats on the bus. They are for the person alone: what was said in one is no
// business of a command that the assistant runs in another.

func (m methods) AskIn(sender dbus.Sender, chat, text string, pictures []string) (string, *dbus.Error) {
	if err := m.byPerson(sender); err != nil {
		return "", m.fail(err)
	}
	if len(text) > MaxAsk {
		return "", m.fail(ErrTooLong)
	}
	id, err := m.src.AskIn(chat, text, pictures)
	return id, m.fail(err)
}

func (m methods) Chats(sender dbus.Sender, limit int32) (string, *dbus.Error) {
	if err := m.byPerson(sender); err != nil {
		return "", m.fail(err)
	}
	chats, err := m.src.Chats(int(min(max(limit, 0), 1000)))
	if chats == nil {
		chats = []api.Chat{}
	}
	return m.json(chats, err)
}

func (m methods) History(sender dbus.Sender, chat string) (string, *dbus.Error) {
	if err := m.byPerson(sender); err != nil {
		return "", m.fail(err)
	}
	history, err := m.src.History(chat)
	return m.json(history, err)
}

func (m methods) OpenChat(sender dbus.Sender, chat string) *dbus.Error {
	if err := m.byPerson(sender); err != nil {
		return m.fail(err)
	}
	return m.fail(m.src.OpenChat(chat))
}

func (m methods) DeleteChat(sender dbus.Sender, chat string) *dbus.Error {
	if err := m.byPerson(sender); err != nil {
		return m.fail(err)
	}
	return m.fail(m.src.DeleteChat(chat))
}

func (m methods) AskWith(sender dbus.Sender, assistant, text string, pictures []string) (string, *dbus.Error) {
	if err := m.byPerson(sender); err != nil {
		return "", m.fail(err)
	}
	if len(text) > MaxAsk {
		return "", m.fail(ErrTooLong)
	}
	id, err := m.src.AskWith(assistant, text, pictures)
	return id, m.fail(err)
}

func (m methods) SetAssistant(sender dbus.Sender, id string) *dbus.Error {
	if err := m.byPerson(sender); err != nil {
		return m.fail(err)
	}
	return m.fail(m.src.SetAssistant(id))
}

func (m methods) PrepareAssistant(sender dbus.Sender, id string) *dbus.Error {
	if err := m.byPerson(sender); err != nil {
		return m.fail(err)
	}
	return m.fail(m.src.PrepareAssistant(id))
}
