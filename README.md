# Hale core

The programs behind the desktop of Hale, in Go:

* `haled`, the root service. It performs typed actions for the assistant, asks the person when an
  action touches the system, keeps a journal and can take changes back.
* `hale-session`, one per logged-in person. It tells the desktop what the assistant is doing.
* `hale-firstboot`, once, on the first start: the person, language, keyboard, time zone, assistant.
* `hale`, the same things from a terminal.

[CONTRACTS.md](CONTRACTS.md) describes every interface between the parts of Hale.

## Build

    make build
    make check
    make install DESTDIR=/some/root

Go 1.27 or newer. The race detector used by `make check` also needs a C compiler.

## Work on the desktop without an assistant

    dbus-run-session -- sh -c 'hale-session --demo demo/story.json & your-program'

`--at waiting` jumps to a moment of the story and stays there, `--lang en` changes the language,
`--speed 3` makes it faster. The moments in `story.json` are `idle`, `working`, `listening`,
`waiting`, `answered` and `done`; `failed.json` has `failed`; `off.json` shows a computer whose
assistant is not set up.
