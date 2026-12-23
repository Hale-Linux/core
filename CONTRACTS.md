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
 "target_subvol": "", "approved": true, "reason": "optional: what the person asked for"}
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

Tools and actions: `sys_btrfs_snapshot` (create, list, diff, rollback), `sys_systemd_manage` (status,
logs, start, stop, restart, enable, disable), `sys_package_env` (flatpak_install, flatpak_remove,
distrobox_create, distrobox_exec, bootc_status, bootc_upgrade, bootc_rollback), `sys_kde_control`
(display_set, audio_route, power_profile, theme_apply, kwin_tile), `sys_gpu_model_orchestrator`
(gpu_telemetry), `sys_network_security` (audit, firewall_add_port, sandbox_run).

### 3.2 Who has to approve

| tier | examples | hybrid (default) | autonomous | locked |
|---|---|---|---|---|
| `read` | status, logs, list, telemetry | runs | runs | runs |
| `session` | app install and removal, sound, display, theme, power profile | runs | runs | asks |
| `system` | services, firewall, update, anything that can be undone | asks, hold Enter | runs | refused |
| `critical` | cannot be undone, or touches a protected unit | asks, password | asks, password | refused |

The mode can be lowered by anyone in the session at once. Raising it is itself a `critical` request.

### 3.3 System bus

`org.halelinux.System1`, object `/org/halelinux/System1`, interface of the same name.

* `ListEvents(u limit, x before) → s`, `ListPending() → s`: JSON arrays, newest first
* `Undo(s event) → s`, `Cancel(s pending)`, `ShowApproval()`
* `GetMode() → s`, `SetMode(s) → s`, `Lockdown()`
* signals `EventsChanged()`, `PendingChanged(u count)`, `ModeChanged(s)`

```json
{"id": "01JFX…", "time": 1766534400123, "actor": "memo | user | system", "uid": 1000,
 "tool": "…", "action": "…", "title": {"tr": "Bluetooth yeniden başlatıldı", "en": "Bluetooth restarted"},
 "detail": {"tr": "…", "en": "…"}, "state": "running | waiting | done | failed | refused | undone",
 "undo": "yes | no | done", "reason": "…"}
```

### 3.4 Approval socket

`/run/hale/approve.sock`, root only, one JSON object per line, used by `hale-approve` alone.

* to haled: `{"op": "subscribe"}`, `{"op": "approve", "id", "hash", "with": "hold | password"}`, `{"op": "refuse", "id"}`
* from haled: `{"ev": "pending", "items": [Pending…]}` after subscribing and on every change,
  `{"ev": "show"}` when the desktop asks to open the screen, `{"ev": "result", "id", "ok", "text"}`

```json
{"id": "…", "hash": "sha256 of the canonical request", "created": 0, "expires": 0, "uid": 1000,
 "title": {"tr": "Wi-Fi güç tasarrufu kapatılacak", "en": "Wi-Fi power saving will be turned off"},
 "rows": [{"label": {"tr": "Ne değişecek", "en": "What changes"}, "text": {"tr": "…", "en": "…"}, "code": "optional"}],
 "undo": {"possible": true, "text": {"tr": "…", "en": "…"}},
 "needs": "hold | password", "asked": {"who": "Memo", "quote": "what the person typed"}}
```

`hale-approve` checks the password itself through PAM (service `hale-approve`, user = `uid`) and only
then sends `with: "password"`. haled rejects an approval whose hash, id or kind does not match.

## 4. hale-session, one per logged-in person

Session bus `org.halelinux.Session1`, object `/org/halelinux/Session1`, interface of the same name.
It is the only thing the desktop talks to.

Properties, with change signals: `State` s (`idle | working | waiting | failed | off`), `Word` s and
`Detail` s (ready to show, in the session's language), `Step` i, `Steps` i (0: unknown), `Since` x (ms),
`Ready` b (the assistant answers), `Configured` b (it has a model), `Pending` i, `Mood` s (`night | day`),
`MoodChoice` s (`auto | night | day`, what the person chose).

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

Signals: `Answer(s id, s kind, s text)`, `FlowChanged()`. Kinds: `text` is the next piece of the answer,
to be appended (an empty piece clears the pieces so far: they were said on the way), `thinking` the next
piece of a thought, `step` a step that began or ended, in words (`Current()` has the list), `done` the
end, with the whole answer, `error` the end, with a sentence that says what did not happen.

`Current()`:

```json
{"id": "…", "ask": "wifi sürekli kopuyor, bak bakalım",
 "state": "working | waiting | done | failed | cancelled", "answer": "…",
 "steps": [{"name": "Kayıtları okudu", "found": "7 kez kopmuş", "state": "done | working | failed"}],
 "pending": {"id": "…", "title": "…", "text": "…"} | null}
```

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
{"step": "partition | format | system | configure | apps | finish", "state": "start | progress | done | failed",
 "overall": 0.42, "bytes": 0, "total": 0, "rate": 0, "eta": 0, "text": {"tr": "…", "en": "…"}, "log": "/run/hale/install.log"}
```

`plan.json` (secrets only ever travel on stdin):

```json
{"version": 1, "language": "tr", "locale": "tr_TR.UTF-8", "timezone": "Europe/Istanbul",
 "keyboard": {"layout": "tr", "variant": ""},
 "disk": {"mode": "erase | alongside", "path": "/dev/vda", "start": 0, "size": 0, "encrypt": false, "passphrase": ""},
 "user": {"name": "deniz", "full_name": "Deniz Kaya", "password": "…", "autologin": false},
 "hostname": "hale", "apps": ["org.mozilla.firefox"],
 "memo": {"mode": "free | key | local | later", "provider": "", "api_key": "", "model": ""},
 "image": {"source": "docker://ghcr.io/hale-linux/hale:45", "target": "ghcr.io/hale-linux/hale:45", "insecure": false}}
```

## 6. First start

The installer leaves `/etc/hale/firstboot.json` (0600) in the new system: the plan without `disk` and
`image`, `password` replaced by `password_hash` (yescrypt), `apps` reduced to those not yet installed.
`hale-firstboot` runs once before the login screen: creates the person, sets host name, language,
keyboard and time zone, hands `memo` to the assistant's setup, labels what the installer wrote into
`/var`, then deletes the file.
