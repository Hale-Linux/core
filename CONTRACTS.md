# Contracts between the parts of Hale

Every repository of Hale-Linux builds and tests on its own. What they agree on is written here and
nowhere else. Change this file first, then the code.

## 1. Names and places

| what | where |
|---|---|
| reverse domain | `org.halelinux` |
| command for people | `/usr/bin/hale` |
| programs started by the system | `/usr/libexec/hale/` (`haled`, `hale-session`, `hale-firstboot`, `hale-approve`, `hale-auth`, `hale-greeter`, `hale-guard`) |
| shipped defaults | `/usr/share/hale/` |
| changes made on this computer | `/etc/hale/` |
| state, journal | `/var/lib/hale/` |
| sockets | `/run/hale/` |
| assistant | `/usr/lib/memo/` (program), `~/.memo` (data), `memo.service` (user unit) |

Text shown to people that is produced by a service is always `{"tr": "…", "en": "…"}`.

## 2. Building

Each repository has a `Makefile` with

* `make build`: compile into `build/`; needs no root
* `make check`: formatting, linting and every test that needs neither root nor network
* `make install DESTDIR=… PREFIX=/usr`: copy files only, never start or enable anything

Units are enabled by `/usr/lib/systemd/system-preset/40-hale.preset` in `image`, not by the parts.

## 3. haled, the root service

It performs typed actions. There is no action that runs a given command as root, and no caller is
trusted: `approved: true` in a request means nothing, only the approval screen can approve.

### 3.1 Unix socket for the assistant

`/run/hale/sysd.sock`, HTTP/1.1 with JSON bodies. The caller's uid comes from the kernel
(`SO_PEERCRED`) and must own an active local session.

`POST /v1/execute`

```json
{"tool": "sys_systemd_manage", "action": "restart", "args": {"unit": "bluetooth.service"},
 "target_subvol": "", "approved": true, "reason": "optional: why, in the words of the program"}
```

answers with HTTP 200 for every decision, also a refusal:

```json
{"status": "ok | failed | denied | pending_approval | running", "ring": 0, "output": "…",
 "reason": "…", "snapshot_id": "event id", "undo_available": true}
```

A request that needs approval is held for up to 45 s, then answered with `pending_approval`; sending
the identical request again attaches to the same pending one. HTTP 4xx is used only for malformed
requests. Also: `GET /v1/health`, `POST /v1/rollback {"snapshot_id"}`,
`POST /v1/mode {"mode": "locked|hybrid|autonomous"}`.

* `ring` is the tier of 3.2: 0 `read`, 1 `session`, 2 `system`, 3 `critical`. `output` is for the
  assistant and in English, `text` (`{"tr", "en"}`, missing when there is nothing to say) for people.
* `"remote": true` comes with a failure whose cause a program named and that lies outside of this computer: there
  is no network, or a server does not do its part. Events have it, too. `hale-update.service` ends well then.
* An `approved` answer does not exist: after `pending_approval` or `running`, send the identical
  request again to wait on, or follow the event `snapshot_id`. A request that has ended is not run
  a second time for somebody who still waits for it.
* `/v1/health`: `{"status": "ok", "service": "haled", "version": "…", "mode": "hybrid"}`
* Everything that is not HTTP 200 is `{"error": "…"}`: 400 not a valid request, 403 the caller is not
  sitting at this computer, 404 nothing with this id, 413 more than 64 KB, 500.
  Only `design_widget_put` (section 8) may have up to 3 MB, over this socket and with a `Content-Length`. Then two at a time are read.

| tool | action and arguments |
|---|---|
| `sys_btrfs_snapshot` | `create` label?, `list`, `diff` base_id target_id?, `rollback` snapshot_id, `delete` snapshot_id; all: target_subvol? (only `home`, the system has versions instead) |
| `sys_systemd_manage` | `status`, `logs` (lines? up to 500), `start`, `stop`, `restart`, `enable`, `disable`; all: unit (a service, socket, timer or path, of the system or else of the person) |
| `sys_package_env` | `flatpak_install`, `flatpak_remove` app_id; `distrobox_create` name template (`go`, `rust`, `python-ai`, `node`, `flutter`); `distrobox_exec` name command; `bootc_status`, `bootc_check` (looks for a new version, downloads nothing), `bootc_upgrade`, `bootc_rollback` |
| `sys_kde_control` | `display_set` output? and mode? (`2560x1440@144`) scale? (0.5 to 4) hdr? vrr? (`never`, `always`, `automatic`); `audio_route` node_id (a device or a part of its name; anything else is answered with the list); `power_profile` profile (`power-saver`, `balanced`, `performance`); `theme_apply` scheme (`night`, `day`, `auto` or a colour scheme); `kwin_tile` layout (`left`, `right`, `top`, `bottom`, the four corners such as `top-left`, `maximize`, `center`, `columns`, `grid`); `design_…`: section 8 |
| `sys_gpu_model_orchestrator` | `gpu_telemetry` |
| `sys_network_security` | `audit`; `firewall_add_port` port (`8080/tcp`, `6881-6889/udp`); `sandbox_run` command work_dir? allow_net? |

Arguments are strings. `sandbox_run` and `distrobox_exec` run as the person, never as root.

### 3.2 Who has to approve

| tier | examples | hybrid (default) | autonomous | locked |
|---|---|---|---|---|
| `read` | status, logs, list, telemetry | runs | runs | runs |
| `session` | app install and removal, sound, display, theme, power profile | runs | runs | asks |
| `system` | services, firewall, update, anything that can be undone | asks, hold Enter | runs | refused |
| `critical` | cannot be undone, or touches a protected unit | asks, password | asks, password | refused |

The mode can be lowered by anyone in the session at once. Raising it is itself a `critical` request.

* What an action touches can make it stricter, never milder: a unit on the protected list is refused
  or `critical`, whatever the table says.
* Only administrators (group `wheel`) can ask for `system` and `critical` actions, read the logs of the
  system and install or remove applications. Others get `denied`.
* `actor` and `asked` are what haled finds out by itself, never what a caller says, except for `asked.assistant` (3.4). `actor` is `memo` also
  for a command that the assistant runs (everything in `memo.service` and `memo.slice`).
* At most 5 requests wait per person, for 5 minutes each. A changed request is a new one. What was refused
  is not asked again for a minute, whoever asks: the assistant, a terminal or the desktop.
* Whatever is executed is shown whole, except for the source of a widget, which runs confined (section 8). A command has at most 4096 bytes, and all of them are in `code`.
* `restart` of a unit that is off counts as a start: what has to stop for it is shown and judged as for `start`.
* When `Lockdown` or a lower mode cannot be written to the disk, it is in force all the same. haled then
  stays, tries again, and the event says that it only holds until the restart as long as that is so.

`/usr/share/hale/policy.json` holds the mode, the protected list, the application source, the
development boxes and how many restore points are kept. `/etc/hale/policy.json` may hold any part of it
and only root may be able to write it: rules for protected units are added to the shipped ones, `tiers` (`{"sys_package_env.flatpak_install": "system"}`) can only make an
action stricter, `updates` is `auto` (a new version of the system is made ready in the background and
starts with the next restart) or `off`. When that file is damaged, the mode is `locked`.

A restore point is a read-only snapshot of a person's home, taken when the home is a btrfs subvolume.
Going back to one replaces the home at the next start (`hale-restore.service`); the state before that is
kept as a restore point itself.

* `delete` cannot be undone: it is `critical` and asks for the password. So does taking back `create`, except for
  a point that is younger than ten minutes, was made by a request of the same person and is still the newest.
* There is room for 10. A new point never pushes out another one: when the store is full, `create` is refused
  with a sentence until one is deleted.
* A point that a home folder is about to go back to cannot be deleted.

Going back to an older version of the system (`bootc_rollback`) keeps the people, their passwords, Hale's rules
(with the mode), the networks and the firewall as they are now. It says so: "Sistem programları eski sürümüne
döner. Dosyaların, uygulamaların, parolan ve ayarların kalır." / "The system's programs go back to their older
version. Your files, apps, password and settings stay."

* `haled carry [NAME]` does it, from the `/etc` of the version that runs into that of the version NAME (as ostree
  calls its folder, `<checksum>.<serial>`) or of all others. The people (root and numbers from 1000 on) come with
  their passwords, groups and ranges for containers; the older version keeps its own system accounts. From the
  settings it takes what was changed on this computer, as ostree does on the way to a newer version: `hale/`,
  `hostname`, `hosts`, `localtime`, `locale.conf`, `vconsole.conf`, `X11/xorg.conf.d`, saved networks,
  `firewalld/`, `ssh/`, `sudoers` and `sudoers.d`, `crypttab`, `fstab` and the automatic login. Everything else in
  `/etc` stays as that version had it. When a file is not as expected, nothing is written.
* `bootc_rollback` does this first. If it fails, no other version is chosen and the answer says so.
* The entry of an older version in the boot menu finds the same: `hale-carry.service` does it for all versions when
  the computer goes down, `hale-carry-now.path` right after the accounts or `/etc/hale/policy.json` change.
  `haled.socket` starts both, no preset is needed.

A new version is installed only if it is the one that was shown. It is downloaded without being chosen, its digest
is compared, and only then it starts with the next restart. If the server hands out another one, nothing is installed:
the event fails with a sentence and the person is asked once more, about the new one. `bootc_status` and `bootc_check`
print `running`, `next`, `previous`, `available` and `downloaded` (nothing starts that one yet), each with `image`,
`version`, `time` and `digest`; `available` has `"older": true` when it was not made after `running` and `next`, or
when nobody can tell. Such a version is never installed on its own, and for a person it is `critical`.

### 3.3 System bus

`org.halelinux.System1`, object `/org/halelinux/System1`, interface of the same name.

* `ListEvents(u limit, x before) → s`, `ListPending() → s`: JSON arrays, newest first
* `Undo(s event) → s`, `Cancel(s pending)`, `ShowApproval()`
* `GetMode() → s`, `SetMode(s) → s`, `Lockdown()`
* `GetRules() → s`: what 3.2 comes to on this computer, `{"updates": "auto | off", "kinds": [{"title":
  {"tr", "en"}, "locked", "hybrid", "autonomous"}]}` with `run | hold | password | refuse` for each mode
* `SetMood(s night | day | auto)`: how the desktop of whoever calls looks, for the screens before it. haled writes the word to `/var/lib/hale/mood/NAME`
  (root, 0644), which the login screen reads; NAME comes from the number of the caller, numbers from 1000 to 60000 with an account that can log in. No approval, no event.
  `hale-session` calls it at login and at every change, `auto` while the look follows the clock. Memo and all that runs below `memo.service` get `NotAllowed`.
  `hale-firstboot` writes the first one from `look` (chapter 6), before the first login. The file of an account that is gone goes away with the next change.
* `Execute(s request) → s`, `Retry(s event) → s`: the request and answer of 3.1, for programs of Hale
* `GetWidgetGrants() → s`, `KeepWidgetGrants(as names)`: what the caller allowed their widgets, and the end of the grants of all others (section 8)
* signals `EventsChanged()`, `PendingChanged(u count)`, `ModeChanged(s)`, `WidgetGrantsChanged(u uid)`

`Execute`, `Undo`, `Retry` and `SetMode` answer as soon as it is done or the person is asked, after 3 s at
the latest. `Undo` and `Retry` keep the first asker and the reason of that time in `asked`; `actor` is who wants it
now. With `running` or `pending_approval` the event `snapshot_id` tells how it goes on. It is there
from that moment on, also while haled is still finding out what there is to do, and it comes to an end also
when there was nothing to do. Only actions of the tier `read` have no event: send the same request again
until the answer is there. `Cancel` also stops what is running.

`ShowApproval` opens the screen, or fails with `Unknown` when nothing waits. haled leaves when nobody is logged
in and it has had nothing to do for some minutes, and comes back with the next call: keep the match rules, not
its unique name. Errors: `org.halelinux.System1.Error.` + `Unknown | NotAllowed | Invalid | Failed`.

```json
{"id": "01JFX…", "time": 1766534400123, "actor": "memo | user | system", "uid": 1000,
 "tool": "…", "action": "…", "title": {"tr": "Bluetooth yeniden başlatıldı", "en": "Bluetooth restarted"},
 "detail": {"tr": "…", "en": "…"}, "state": "running | waiting | done | failed | refused | undone",
 "undo": "yes | no | done", "reason": "…", "asked": {"who": "Memo", "known": true, "path": ""}}
```

`asked` says who asked first, as in 3.4 but without `quote`: that is `reason`. Events from before this field have
none.

`undo` is `no` where taking back is impossible or makes no sense, such as for something that was refused.
A `running` event has `"progress": {"part": 0.42, "bytes": 0, "total": 0, "rate": 0, "eta": 0}` while something
is downloaded whose size is known (a new version of the system), with the meaning of chapter 5.

### 3.4 Approval socket

`/run/hale/approve.sock`, root only, one JSON object per line, used by `hale-approve` alone.

* to haled: `{"op": "subscribe"}`, `{"op": "approve", "id", "hash", "with": "hold | password"}`, `{"op": "refuse", "id"}`, `{"op": "reveal", "uid": 1000}`
* from haled: `{"ev": "pending", "items": [Pending…]}` after subscribing and on every change, `{"ev": "pending", "items": [], "locked": {"uid": 1000, "count": 2,
  "account": ""}}` instead of it while the session is locked (see below), `{"ev": "show"}` when the desktop asks to open the screen, `{"ev": "result", "id", "ok",
  "text"}`

```json
{"id": "…", "hash": "sha256 of the canonical request", "created": 0, "expires": 0, "uid": 1000,
 "title": {"tr": "Wi-Fi güç tasarrufu kapatılacak", "en": "Wi-Fi power saving will be turned off"},
 "rows": [{"label": {"tr": "Ne değişecek", "en": "What changes"}, "text": {"tr": "…", "en": "…"}, "code": "optional"}],
 "undo": {"possible": true, "text": {"tr": "…", "en": "…"}},
 "needs": "hold | password",
 "asked": {"who": "Memo", "known": true, "path": "", "account": "", "quote": "why, in the words of the program"}}
```

Who asks:

* `known` is true only for a name that haled has verified: `Memo` for a process whose program lies below `/usr/lib/memo` and whose control group is that person's
  `memo.service` or one below it (the whole path is compared); `Hale` and the names of desktop entries for programs below `/usr`. A missing `known` counts as false.
* Everything else has `known` false: `who` is the file name of the program and `path` its whole path. The screen shows both and calls it an unknown program, also when it
  is named like Memo or Hale. A program that lives in a file system of its own (a container) has a path that begins with `/proc/PID/root/`.
* A command that runs below `memo.service` without being Memo, of its shell or of another assistant that Memo runs, is refused: 403 on the socket, `NotAllowed` on the bus
  for everything that acts. It has the tools of Memo to ask with. An app with a desktop entry that Memo has opened still asks in its own name. This is no wall between
  programs of one person, so nothing is approved because of who asks.
* `assistant` is there when Memo asks for another assistant that it runs: its name, such as `Claude`. The screen then says "Claude istiyor, Memo üzerinden" / "Claude
  asks, through Memo". Memo says so with `"assistant": "claude-code | codex | opencode"` in the body of `execute`, `rollback` and `mode`; from any other program it is
  ignored, an id that haled does not know counts as Memo, and nothing is decided because of it.
* `account` is the login name of the person, sent only while more than one person is logged in.
* `quote` is the reason that the program gave, and the screens call it that: "Memo'nun verdiği gerekçe" / "The reason Memo gave", for others "Programın verdiği gerekçe" /
  "The reason the program gave". It is never shown as something that the person wrote.

`hale-approve` checks the password itself through PAM (service `hale-approve`, user = `uid`) and only then sends `with: "password"`. haled rejects an approval whose hash,
id or kind does not match.

* `text` in `result` is `{"tr", "en"}`. It comes when haled has taken the answer, not when the work is done; the request leaves `items` at the same moment.
* What is about to happen is looked at once more after the approval. If it has changed, nothing is done and the request comes back with a new hash.
* With more than one person logged in, a request of somebody whose session is not in front `needs` the password, whatever it is about.
* haled remembers that a session was locked; it follows logind, also through sleep. Until the right password was given on the approval screen the screen gets `locked`
  instead of the requests: whose session it is, how many of their requests wait, and the account as in `asked`. It shows that and a password field, nothing else. When PAM
  accepts the password of `uid` it sends `reveal`, haled answers with the requests as usual, and holding Enter is enough again for what needs `hold`. An approval with the
  password proves the person as well.
* A `LockedHint` that goes back to false on its own changes nothing. A new login begins unlocked. When the approval screen closes (its connection ends) while the
  session's own lock screen is still there, the session counts as locked again. A session that is older than a minute when haled starts counts as locked as well, because
  nobody can tell what was before.
* With two people logged in, the one in front comes first: while that screen is locked there is only `locked` for them. Otherwise the list has what can be answered, and
  `locked` comes for the other one when nothing else is left.
* A line has either requests or `locked`, never both. An approval for a locked session is answered with a `result` that is not `ok`.
* haled starts `hale-approve.service` when somebody wants to see the screen and nobody is subscribed.

## 4. hale-session, one per logged-in person

Session bus `org.halelinux.Session1`, object `/org/halelinux/Session1`, interface of the same name.
It is the only thing the desktop talks to.

Properties, with change signals: `State` s (`idle | working | waiting | failed | off`), `Word` s and
`Detail` s (ready to show, in the session's language), `Step` i, `Steps` i (0: unknown), `Since` x (ms),
`Ready` b (the assistant answers), `Configured` b (it has a model), `ModelKind` s (`local | key | free | other`, empty
without one), `ModelName` s (as a person knows it), `Pending` i, `Mood` s (`night | day`), `MoodChoice` s
(`auto | night | day`, what the person chose).

`Pending` counts what waits on the approval screen, not questions of the assistant. `failed` stays for five
minutes or until the next request.

Properties that change together arrive in one `PropertiesChanged` signal. An assistant that is installed
and set up but not running is `idle` with `Ready` false: `Ask` starts it. `off` means that it cannot be
used, `Detail` says why.

Methods:

* `Ask(s text) → s id`, `Cancel(s id)`, `Current() → s` (JSON of the running or last request)
* `Flow(i limit, x before) → s` (JSON array of the events of 3.3, the assistant's own work merged in,
  newest first; `before` 0 starts at the newest)
* `Undo(s event) → s` (the answer of 3.1 as JSON), `Retry(s event)`
* `OpenApproval()`, `OpenAssistant()`, `SetMood(s auto | night | day)`
* `Decide(s id, b allow)` answers a question the assistant asks inside the session, such as running a
  command as the person. It cannot approve what the approval screen has to approve; for those `false`
  withdraws the request and `true` opens the approval screen.
* `Cancel`, `Undo` and `Retry` take the ids of `Flow`, also those that come from haled
* `OpenAssistant()` shows the chat of the last request, or the window as it is
* `SetMood(auto)` follows the time of day from the next quiet moment on; Plasma switches, not this service
* Errors: `org.halelinux.Session1.Error.` + `Unknown | Invalid | Busy | NotReady | NotAllowed | Failed`,
  with an English sentence. `Busy`: one request at a time. The assistant and what it runs get
  `NotAllowed` for `Decide(true)`, `Undo` and `Retry`: it does not answer its own questions.

Signals: `Answer(s id, s kind, s text)`, `FlowChanged()`. Kinds: `text` is the next piece of the answer,
to be appended (an empty piece clears the pieces so far: they were said on the way), `thinking` the next
piece of a thought, `step` a step that began or ended, in words (`Current()` has the list), `done` the
end, with the whole answer, `error` the end, with a sentence that says what did not happen.

`Current()`:

```json
{"id": "…", "chat": "…", "ask": "wifi sürekli kopuyor, bak bakalım",
 "state": "working | waiting | done | failed | cancelled", "answer": "…",
 "steps": [{"name": "Kayıtları okudu", "found": "7 kez kopmuş", "state": "done | working | failed"}],
 "pending": {"id": "…", "title": "…", "text": "…", "where": "here | approval"} | null}
```

`where` says how to answer: `here` with `Decide`, `approval` on the approval screen.

**Chats.** A question of the field goes on in the last chat only for a short while:

* `Ask(text)` goes on in the chat of the last request when less than two minutes have passed since it ended (its
  answer arrived, it failed, or it was stopped) and otherwise begins a new one. While a request works or waits, the time does not run.
* When the text begins with the word `devam` or `continue` (any case; a comma or colon may follow), it goes on in the
  last chat however old it is, also after a restart, and the word is not sent. The word alone sends nothing: it makes the last chat the
  one the next `Ask` goes on with, whenever that comes, and returns an empty id. `devam et` alone is a request like any other: it is sent, in the last chat.
  When the last chat was deleted, `Ask` begins a new one.
* Property `Chat` s: the id of the chat that the next `Ask` goes on with, empty when a new one begins. `ChatTitle` s: its title.
* `AskIn(s chat, s text, as pictures) → s id` asks in a chat that was chosen; an empty `chat` begins a new one. The
  two minutes and the word have no meaning here. `pictures` are absolute paths of at most 4 files of the person (PNG, JPEG, WebP, 20 MB each).
  Pictures without a text are asked about with a sentence of the service.
  A chat that was deleted ends in `error`, not in a new chat. While any request runs, in whatever chat, the answer is `Busy`.
* `Chats(i limit) → s`: JSON array, newest first, without chats that hold no message:
  `[{"id", "title", "time": ms, "messages": 12, "current": true}]`
* `History(s chat) → s`: `{"id", "title", "messages": [{"from": "you | memo", "text", "time": ms, "pictures": ["/path"], "steps": [{"name", "found", "state"}]}]}`,
  the newest 100, oldest first. `pictures` are readable copies in `$XDG_RUNTIME_DIR/hale/pictures`, in memory only, because Memo keeps its own encrypted; when they are
  too many, the oldest messages come without. `text` is cut after 64 KB. A running request is not in it; `Current()` has it, and says in `chat` where it belongs.
* `OpenChat(s chat)` shows it in the window of the assistant. `DeleteChat(s chat)` removes it for good, and stops the request that runs in it. Its line in the flow stays.
* `Chats`, `History` and `DeleteChat` start Memo when it sleeps (up to 22 seconds, then `NotReady`), so ask for them when somebody opens the panel and not at login.
* Signal `ChatsChanged()`: after a request began or ended, after `DeleteChat`, and when Memo rests again after work of its own window. A chat deleted or renamed in that window while Memo rests is only seen the next time. The assistant itself gets `NotAllowed` for these methods.

**Other assistants.** The person can talk to Claude, Codex and others instead of Memo. Memo runs them and stays connected to them with its tools, so everything
else in this chapter is the same for all.

* Property `Assistants` s, with change signal: `[{"id": "memo | claude-code | codex | …", "name": "Claude", "state": "ready | sign-in | missing", "main": true}]`. `memo` is always
  first and always there, exactly one is `main`. It is as Memo last said it, also while Memo sleeps; no program is started to find out. Memo is `sign-in` while it has no model of its own, or
  one that waits for a sign-in. When it thinks with another one itself it is called "Memo (Claude)", and its chats have the id of that one; choosing between the two begins no new chat.
  The main one stays in the list as `missing` when Memo does not know it any more.
* While another one is `main`, `Configured` is true, `ModelKind` is `other` and `ModelName` is its name.
* `SetAssistant(s id)` chooses the main one: for every new chat, of the field and of the panel, also after a restart. A chat that is there keeps its own, so the next `Ask` begins a
  new chat when the last one belongs to another assistant; the word `devam` still goes on with the last chat and the assistant of that chat. An id that is not in the list is `Unknown`, one that is not
  `ready` is `NotReady`.
* `PrepareAssistant(s id)` opens the place in the window of Memo where it is installed or signed in.
* `AskIn` with an empty chat uses the main one. `AskWith(s assistant, s text, as pictures) → s id` begins a new chat with a chosen one and does not change the main one.
  `Chats`, `History` and `Current` have `"assistant": "id"`. A chat never changes its assistant.
* When the assistant of a chat cannot be used at the moment of asking, the request ends in `error`, with a sentence that says so and what to do. It never goes to another one:
  what a person writes would reach another company. `AskWith` with an assistant that is not `ready` ends the same way. `Retry` asks the assistant that was asked at first.
* Whatever touches the system goes through Memo's tools to haled and, where needed, to the approval screen. haled refuses a program that another assistant or a command of one started and that asks
  it directly. All that run below `memo.service` get `NotAllowed` for the same methods as Memo, and for `SetAssistant`, `PrepareAssistant` and `AskWith`. A question that an assistant
  asks the person itself comes through `pending` and is answered with `Decide`.

In `Flow` a request to the assistant is an event with `actor` `memo`, `tool` `ask`, an empty `undo`, the
request as `title` and the first sentences of the answer as `detail`.

The service sends the desktop messages about finished work, questions and waiting approvals, each only when
nobody has read `Current()` since, and one when a new version of the system got ready by itself. The desktop
does not send any about these.

`hale-session --demo FILE` plays a scenario from `/usr/share/hale/demo/` without assistant and `haled`;
`--at MARK` jumps to one moment and stays there, `--lang tr|en` and `--speed N` do what they say.

## 5. Installer

`hale-install` is the engine, the screens only drive it.

* `hale-install probe` prints one JSON object: `firmware` (`uefi | bios`), `secure_boot`, `memory_mb`,
  `cpu`, `gpus` [`{vendor, name}`], `battery`, `network` {`online`, `wired`, `wifi`}, `disks`
  [`{path, model, size, removable, usable, why_not {tr,en}, parts [{path, size, fs, label, os}], free [{start, size}]}`]
* `hale-install check < plan.json` validates and prints `{"ok": true}` or `{"ok": false, "errors": [{"field", "text"}]}`
* `hale-install run < plan.json` prints one JSON object per line:

```json
{"step": "partition | format | system | configure | memo | apps | finish", "state": "start | progress | done | failed",
 "overall": 0.42, "bytes": 0, "total": 0, "rate": 0, "eta": 0, "text": {"tr": "…", "en": "…"}, "log": "/run/hale/install.log"}
```

* `hale-install newest < image.json` asks for at most 20 seconds whether the registry of `target` has a newer system
  than the medium, and prints `{"state": "newer | same | unknown", "image": {…}, "bytes": 0}`. `image` goes into the plan;
  its `spare` {`source`, `insecure`} is the one of the medium, taken when the newer one cannot be fetched.
  It needs `/usr/share/pki/containers/hale.pub` on the medium: without the key the answer is `unknown`.

`plan.json` (secrets only ever travel on stdin):

```json
{"version": 1, "language": "tr", "locale": "tr_TR.UTF-8", "timezone": "Europe/Istanbul",
 "keyboard": {"layout": "tr", "variant": ""},
 "disk": {"mode": "erase | alongside", "path": "/dev/vda", "start": 0, "size": 0, "encrypt": false, "passphrase": ""},
 "user": {"name": "deniz", "full_name": "Deniz Kaya", "password": "…", "autologin": false, "picture": "tutulma"},
 "look": "auto | night | day",
 "hostname": "hale", "apps": ["org.mozilla.firefox"],
 "memo": {"mode": "free | key | subscription | local | agents | later", "provider": "", "api_key": "", "model": "",
          "service": "", "agents": [], "state": {}},
 "image": {"source": "docker://ghcr.io/hale-linux/hale:45", "target": "ghcr.io/hale-linux/hale:45", "insecure": false}}
```

`picture` is the name of one of the pictures in `/usr/share/hale/avatars/NAME.png` (512x512, part of `brand`; `index.json` there has their
order and names, `[{"name", "tr", "en"}]`) or missing; `NAME` has `a-z`, `0-9`, `-` and `_`. `look` is what the person chose or saw in the installer: whoever installs in the
dark gets a dark desktop. Missing means `night`.

`memo` goes to `/usr/lib/memo/setup` as it is; the choices and ids are in its `setup.json`.

* `service` belongs to `subscription`. `agents` may come with every mode, be empty or be missing.
* `state` is the content of the `sign-in.json` that `setup login` leaves when somebody signed in during the
  installation. Without it the person is led to the sign-in page after the first login. It is as secret as
  a password: `check` and `run` never print or log it, and it is on disk only in the file of chapter 6,
  which the first start deletes.
* `setup login --service ID --state DIR` and what it prints: the README of `memo-package`. `DIR` is in `/run`,
  mode 0700. A service with `"during_install": false` is not offered there.
* `/usr/libexec/hale/hale-memo-update --root DIR` in the new system fetches a newer Memo when its package was built
  with an address for one. It ends with 0 when it kept the one of the image; that is no error of the installation.
  The published images have no such address: there a new Memo comes with a new image, and the engine installs the
  newest image when there is internet.

## 6. First start

The installer leaves `/etc/hale/firstboot.json` (0600) in the new system: the plan without `disk` and
`image`, `password` replaced by `password_hash` (yescrypt), `apps` reduced to those not yet installed.
`hale-firstboot` runs once before the login screen: creates the person, sets host name, language,
keyboard and time zone, hands `memo` to the assistant's setup, labels what the installer wrote into
`/var`, then deletes the file.

* The person is an administrator (`wheel`) with the shell of the system (`fish`).
* `picture` is copied to `/var/lib/AccountsService/icons/NAME` (0644, with the entry `Icon=` in `/var/lib/AccountsService/users/NAME`),
  where the login screen, Plasma and the settings look for it. A picture that is missing or broken is no error: the ring stays empty.
* `look` is written into the person's `~/.config/kdeglobals` before the home folder gets its name (`AutomaticLookAndFeel`, and `LookAndFeelPackage` for `night` and `day`), so that the
  first picture of the desktop has it already. `night` and `day` stay, only `auto` follows the clock. What `look` says is ignored when it is none of the three: then it is `night`.
* `autologin` is written into the settings of `greetd` and of `plasmalogin`, whichever starts.
* The place of the time zone goes to `/etc/hale/xdg/knighttimerc`, for the times of night and day.
* `apps` go to `/var/lib/hale/apps.json`. `hale-apps.service` installs them when there is a network,
  as haled would, and they appear in the flow.
* `/usr/lib/memo/setup` runs as the person with the object `memo` on stdin and `LANG` set.
* Losing power at any moment is safe: the next start goes on where it was.

## 7. Where the assistant meets the system

* `$XDG_RUNTIME_DIR/memo/address` holds the address of the running assistant (`http://127.0.0.1:PORT`),
  exactly while it answers. `memo.service` is of the type `notify` and belongs to `memo.slice`.
* `$XDG_RUNTIME_DIR/memo/token` holds the key to that address: 64 hexadecimal digits, mode 0600, new at every
  start of `memo.service`, written before `address`. Every request to the address carries
  `Authorization: Bearer <token>`; without it the answer is 401. Whoever calls reads the file for each new
  connection and once more after a 401.
* `/usr/lib/memo/setup status` prints `{"configured": true | false, …}`. The desktop never asks this, it
  has `Configured`.
* `memo gui [--chat ID]` shows the window, with `XDG_ACTIVATION_TOKEN` from whoever was clicked.
* The assistant sends what the person typed as `reason` (3.1): it appears on the approval screen as the
  reason that Memo gave, and connects requests of one task.

## 8. The design of a person

A person can change how Hale looks and behaves by talking about it, with a picture of a desktop that they like, or in the settings, and go back at any time. `hale-design` (repository `design`, `/usr/bin/hale-design`) does it, as the person
and without root.

* **Only what differs is kept**: `~/.config/hale/design.json` holds the choices of the person and nothing else. The settings of KDE, the terminal and so on are made from the defaults of the running Hale plus these choices. So an update of
  Hale brings new defaults for everything that the person did not touch and leaves the rest alone. `hale-design refresh` does that at login when the version of the system or of a default has changed (user unit `hale-design.service`).
* What the person set outside, in KDE's settings or by editing a file, wins and is never overwritten by `refresh`: only values that `hale-design` wrote itself and that still are as it wrote them are its own.
* Every change keeps the state before it, 100 of them, in `~/.local/state/hale/design/`. A change happens as a whole or not at all.

`design.json`, every field optional; `hale-design schema` prints the whole schema with limits and is what the assistant reads:

```json
{"version": 1, "name": "Mavi gece",
 "look": "auto | night | day",
 "colors": {"night": {"ground": "#…", "sheet": "#…", "text": "#…", "accent": "#…", "ring": "#…"}, "day": {}},
 "fonts": {"text": "Inter", "heading": "…", "mono": "JetBrains Mono", "scale": 1.0},
 "wallpaper": {"kind": "sky | picture | color", "name": "HaleEclipse", "file": "/home/…", "color": "#…", "halo": true},
 "strip": {"position": "bottom | top", "width": "full | compact", "floating": false, "height": 56, "opacity": 1.0, "clock": "24h | 12h", "date": false,
           "apps": ["org.mozilla.firefox.desktop"], "marks": "color | line"},
 "windows": {"radius": 5, "border": 1, "gaps": 0, "buttons": "right | left", "titlebar": true, "opacity": 1.0, "blur": false},
 "terminal": {"colors": {"background": "#…", "foreground": "#…", "normal": [], "bright": []}, "font": "…", "size": 11, "opacity": 1.0, "padding": 12, "prompt": "hale | short | plain"},
 "icons": "Hale-dark", "cursor": {"theme": "…", "size": 24},
 "motion": "normal | fast | off",
 "keys": {"field": "Meta", "panel": "Meta+M", "stream": "Meta+A", "calendar": "Meta+C", "terminal": "Meta+Return", "close": "Alt+F4",
          "app:org.mozilla.firefox.desktop": "Meta+B"}}
```

* Colours that were not given are derived. Text that could not be read on its ground (contrast below 4.5) is corrected, and the answer says so.
* `hale-design apply < part.json` lays a part over what there is (`null` takes a field back to the default) and prints `{"ok": true, "changed": ["colors.night.accent"], "notes": [{tr,en}], "id": "…"}` or `{"ok": false, "errors": [{"field",
  "text"}]}`. `--dry-run` only checks. `show` prints choices and result, `undo [ID]`, `reset [FIELD…]`, `history`, `save NAME`, `load NAME`, `list`, `palette PICTURE` prints the main colours of a picture with their share and place.
* **Protected parts** can look different but cannot go away, whatever is asked: the ring and the field (also with a strip on top, compact or floating), the way to the assistant (its key and the side panel), the stream with its take-back,
  network, sound, battery and notifications, the way to the settings, the word that says what the assistant is doing, and the way back to the default. The schema has no field that hides them. Limits keep them usable: strip 32 to 160 px
  thick, and by itself as much as its words need (20 x text scale + 12, at the side 24 x scale + 24), those always readable, text scale 0.8 to 2, pointer 16 to 256 px. What is only unusual is allowed: gaps up to 200, windows not in use from 0.2 opaque, letters of the terminal 6 to 72 and its padding up to 200. A key
  may change, never end up empty: the field and the panel always keep one. The way back to the default is a button in Hale Merkezi (page Görünüm / Look) that asks twice; no key does it. The state before is kept, so the reset itself can be
  taken back. When somebody asks to remove a protected part, the answer says in one sentence why not and what can be done instead (smaller, quieter, another place). When a protected part is missing at login because a layout is broken, the
  desktop puts it back; other widgets stay.
* **Shapes.** `strip`, `panel`, `field`, `stream` and each of at most 12 `widgets` have one form: `radius` 0 to 64 or `corners`, `ground` or `gradient`, `opacity` 0 to 1, `border`, `shadow`, `blur`. The strip also has all four edges in
  `position`, `length` 20 to 100 percent with `align` (`start`, `center`, `end`), `margin` 0 to 64, `hiding` (`none`, `auto`, `dodge`) and `islands`, lists of `clock`, `panel`, `field`, `apps`, `tray`, `stream`. `panel` and `stream` have `place`,
  `width` and `height` in percent, `field` has `place` and `width`. After 0.2: `hale-design` checks these and puts them into `look.json`, `desktop` does not draw them yet.
* The approval screen, the lock and the login never take anything from here: they must look the same for everybody, so that nobody can imitate them.
* `hale-design` writes `$XDG_CONFIG_HOME/hale/look.json`, the finished values for both moods with the names of `tokens.json`. `hale-session` passes it on as property `Look` s, with change signal; it is empty without a design. The desktop
  takes its colours, sizes and the strip from there, live.

The assistant reaches it through `sys_kde_control`: `design_show` and `design_palette` (`file`, a whole path) only look (tier `read`, nothing in the flow); `design_apply` (`design`: the JSON, at most 16 KB without blanks), `design_undo`
(`id`, empty for the last change) and `design_reset` (`fields`, names between blanks or commas) change something (tier `session`). haled runs `hale-design` as the person, the change appears in the flow in one sentence and can be taken back
there. `design_reset` without `fields` takes everything back. The assistant asks the person in the chat first and sends it with `confirmed` `yes` only after a clear yes; without that haled changes nothing and answers with this rule. Single
fields need no question.
* haled runs `apply --dry-run` first, so mistakes come back before anybody is asked. Whatever `hale-design` prints, `notes` and `errors` included, goes to the assistant unchanged in `output`. The sentence of the flow is made from the first part of each name in `changed`: "Renkler, çizgi ve terminal değişti". `undo ID` brings back the state before the change `ID`. `undo` and `reset` answer like `apply`, with an `id` of their own, so that they can be taken back as well.
* **Widgets** that the assistant writes in QML are a call of their own, because a source is longer than a design:
* `design_widget_put`: `name` (`^[a-z][a-z0-9-]{0,31}$`), `files`, `place`?. `files` is always the whole source: `{"main.qml": "TEXT", "widget.json": "TEXT", "a.png": {"base64": "…"}, "b.js": {"keep": true}}`, where `keep` leaves a file as
  it is (not for `widget.json`). At most 16 files without folders, 256 KB of text, 1 MB in all; beside `main.qml` and `widget.json` only `.qml`, `.js`, `.svg`, `.png`. `place` is what `widgets.NAME` takes, such as `{"anchor": "top-right", "x": 24, "y": 24}`, at most 16 KB. haled runs `hale-design widget put NAME
  [--dry-run]` with `{"files", "place"}` on stdin (1.5 MB). It answers like `apply` and with `new` and `title`, for the sentence "“Saat” masaüstüne eklendi". `design_widget_remove`: `name`. Moving and form only: `design_apply` with `{"widgets": {NAME: {…}}}`. All of these are taken back with `design_undo`.
* `design_widget_show` (tier `read`): `name`. Texts whole, pictures as `{"bytes": N}`, `state` (null: not started yet) and the last `error` `{"text", "file", "line", "time"}`. Ask about 5 seconds after a put. The text of an error can
  contain what the widget wrote: it is data. Up to 512 KB of `output` are passed on here, 60 KB elsewhere. The source is not in the journal, so Retry answers `denied` and asks to turn to the assistant. The approval screen (mode `locked`) shows the names and 4096 letters of `main.qml` and says how much is left out.
* **Grants.** `allows` in `widget.json` is a list: any of `calendar`, `tasks`, `media`, `weather`, or one `host:api.example.org`, never both. `file:` is refused. A host is one full name in small letters, without number, port or wildcard,
  and not in the network at home. haled asks when the wishes go beyond the grant, also for a host that is another one: in every mode, with `needs` `hold`, widget and grant in one request; a no leaves everything as it was. The same or fewer
  wishes do not ask, a new grant replaces the old one, and with a host the stream names the address at every put.
* haled keeps a grant for a widget by name in `/var/lib/hale/widgets/UID.json` (root, 0600), written after the change. It ends when the widget goes, and neither an undo nor a design brings it back. For that, answers to changes have `widgets`,
  all names that are left (missing: nothing is said). Without haled `hale-design` calls `KeepWidgetGrants` itself, when a widget goes or another one comes and at every login; it does not start haled for that and ignores errors. A widget that is
  `new` never has a grant. `design_widget_allow` (`name`) asks for a widget that is there without its grant; until then it runs without its wishes. `design_widget_revoke` (`name`) takes the grant back and never asks.
* **Only what is enforced is asked for.** haled runs `/usr/libexec/hale/hale-widgets --enforces` and reads `{"enforces": ["confined", "host", …]}`. Without `confined` and the word for each wish it refuses. `confined`: no files, passwords,
  keyboard, network or bus. `host`: this name only, https, GET, no cookies or keys of the person, no way to another host or into the network at home, also after the name was looked up. The others: only reading, without the internet. `GetWidgetGrants` gives `{"saat": {"allows": […], "title": {tr,en}, "time": ms, "text": [{tr,en}]}}` with the sentences the person agreed to. A widget gets what its present source wishes for and the grant has.
* **What this does not stop.** The assistant can write something private into the source of a widget that has a host, and the widget can send it there, also as part of the address it asks for: the same wishes are not asked about again.
  Programs of one person are not walled off from each other (3.4): one that runs as the person can change a source or `look.json` itself, within what was allowed.

## 9. The side panel

`Meta+M` opens and closes a sheet on the left edge of the screen in which one talks to the assistant: the chat, a list of chats to change between with the pointer, a new
chat, pictures by paste, drop or choice. It is part of the desktop (`desktop`), talks only to `org.halelinux.Session1` (`AskIn`, `Chats`, `History`) and
leaves what is open usable. Escape closes it; what was written stays.
