---
name: verify-herdr-nsgo
description: Drive the real herdr-nsgo app (macOS desktop build under `nsgo dev -automation`, isolated app id) the way a user does — press, type, read the screen, screenshot — and prove a UI change works against this Mac's live herdr-core. Use before calling any herdr-nsgo UI or behavior change done, or to reproduce a visible bug.
---

# Verify herdr-nsgo

Scripts live in `.claude/skills/verify-herdr-nsgo/scripts/` (below: `S=.claude/skills/verify-herdr-nsgo/scripts`, run from the repo root). Feature recipes: [`features/README.md`](features/README.md).

## Safety rules (read first)

- The app runs as **`dev.herdr.nsgo.verify`**, never `dev.herdr.nsgo`: the user's own hosts, key and prefs are untouched. Its data is scratch.
- `--seed-local` connects to **this Mac's live herdr-core** (`hc connect`) and shows the user's **real sessions**, including the agent session you run in. Open and read them only. Never send, interrupt (`session-interrupt-btn`), approve/deny prompts, change model/effort, or press keycaps in a session you did not create. To prove sending, create a scratch Shell session (features/session.md) and end it.
- Never stop or restart hc/herdr-core and never cut the Mac's network. Simulate "machine gone" in the app (instance card's `保持连接` switch).

## Launch

```sh
$S/cleanup                 # empty data dir; safe when nothing runs
$S/launch --seed-local     # or plain `launch` for the onboarding (no host) state
```

`launch` builds the desktop app with `go tool nsgo dev -automation -hot-reload=false -host 127.0.0.1 -port 18765 -id dev.herdr.nsgo.verify -name herdr-nsgo-verify` in its own process group (log and pid in `$TMPDIR/verify-herdr-nsgo/`), waits until the app shows its window, then runs `doctor`. Ready = `doctor: OK`. Cold build 2–6 min, warm ~30 s; run it with a long timeout or in the background. Code changes need `cleanup --keep-data && launch` (hot reload is off so view refs stay stable).

## Doctor

`$S/doctor` (read-only): our nsgo dev pid alive, `.nsgo/automation.yaml` present, app connected and not building, window title `herdr-nsgo-verify` (proves the isolated id), a snapshot succeeds, plus commit (`+dirty`), NSGo version and current `screen-*` id. Run it first whenever anything looks off.

## Drive

`$S/auto <method> '<params json>'` posts one request to the automation and prints the answer:

| Do | Command |
| --- | --- |
| Read the screen (roles, names, `id=` test IDs, `text=` field values, states) | `$S/auto snapshot` |
| Press | `$S/auto press '{"selector":"id:home-settings-btn"}'` (`"mode":"long"` for long-press) |
| Type | `$S/auto type '{"selector":"id:home-search","text":"pstack","clear":true}'` |
| Key | `$S/auto key '{"key":"Escape"}'`, `'{"selector":"id:form-user","key":"a"}'` |
| Wait | `$S/auto wait '{"selector":"id:screen-home","timeout_ms":20000}'` (`"gone":true` to wait for removal) |
| Scroll | `$S/auto scroll '{"selector":"id:settings-scroll","by":600}'` |
| Find | `$S/auto find '{"selector":"text:设置"}'` |
| Screenshot | `$S/auto screenshot <path.png>` |
| App log | `$S/auto logs '{"lines":100}'` |

Selectors: `id:<TestID>` (prefer), `text:<text>`, `label:<name>`, `role:<role> <name>`, `a >> b`, `>> nth=1`. Most TestIDs are in `screen_*.go` / `components.go` (`grep -n 'TestID' screen_home.go`). Per-session IDs embed the TermKey, e.g. `session-row-verify-local::t1d`, `session-row-verify-local::kr/t5n` (relayed). Every step answers `settled` and the `nsgotest` line it maps to.

## Evidence

Put each run in `.nsgo/verify/<YYYYmmdd-HHMMSS>-<feature>/` (gitignored, kept by cleanup): `before`/`after` `snapshot.txt` + `.png`, the commands run, and `doctor.txt`. Proof standards:

- Drive the user path (buttons, fields); no internal setters, no editing storage except the documented seed.
- Capture the action and the resulting state, not only the final screen.
- Check the side effect too: prefs and hosts live in `~/Library/Application Support/dev.herdr.nsgo.verify/storage.json` (keys `herdr-nsgo.prefs.v1`, `herdr-nsgo.hosts.v2`, values are JSON strings: `jq -r '.["herdr-nsgo.prefs.v1"]' … | jq`); remote effects show on a second view (another session's screen, `hc` CLI).
- Desktop window is 480×640, the phone layout (`< 680px`). Wide-layout or Android/iOS-only behavior (Keystore, notifications, OTA) is not covered here: say so instead of claiming it.

## Cleanup

`$S/cleanup` kills the process group launch started (and the built `herdr-nsgo-verify.app` by its path), removes the stale session file, deletes `dev.herdr.nsgo.verify`'s storage, prefs, caches and keychain items, and the overlay. `--keep-data` stops the app only. It never touches `.nsgo/verify/`, `dev.herdr.nsgo` or hc.

## Gotchas

- **"the automation stopped following window 1: assignment to entry in nil map"**: NSGo bug (v0.4.0 and v0.5.0): `nsgotest` `newLiveApp` leaves `App.Permissions` nil and the app asks for the notification permission at start. `scripts/overlay` builds a patched copy of go.mod's NSGo version and `launch` uses it via `GOWORK` only; go.mod and the module cache stay untouched. When NSGo fixes it, overlay prints nothing and launch builds plain. After an NSGo upgrade, if overlay fails, re-check `newLiveApp` by hand.
- **Typed text gets its first letter capitalized** (macOS text system; the host form's inputs set no `AutoCapitalize`): `local` is saved as `Local`, `root` as `Root`. Don't rely on typed case-sensitive values; that is why the local host is seeded. Treat it as a product finding when the change is about the host form.
- Another `nsgo dev -automation` for this directory owns `.nsgo/automation.yaml` → launch refuses; don't kill it, ask the user.
- `view:` refs die on every launch/reload; use `id:` selectors in recipes.
- Home lists real sessions whose count and order change by the minute; assert on IDs you created or on structure, not on totals.
