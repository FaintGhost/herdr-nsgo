# Session view

The user opens a session from Home and reads it as a structured chat (Claude, Codex, Gemini, Pi/OMP transcripts) or as the live terminal, and can send input to it.

## Sub-features

- `session-open` opens a row into `screen-session` with route tag (`直连 · 1ms` / relayed).
- `chat-mode` transcript, context pill, tool summaries, collapsed thinking, load older.
- `vt-mode` live terminal with keycaps.
- `composer-send` sends text (scratch session only).

## How to get to it (user POV)

- Home → a session row (`session-row-<instance>::<addr>`).
- Inbox → `查看结果` / attention card open buttons.
- In a session, `切换会话` (`session-switcher-btn`).

## Driving it with auto

Preconditions:

- `$S/launch --seed-local`; Home connected.

- **Open (read-only).** Run `$S/auto press '{"selector":"id:session-row-verify-local::<addr>"}'` then `wait` for `id:screen-session`. Snapshot shows `session-back-btn`, `session-switcher-btn`, `session-route-tag`, `session-mode-chat`, `session-mode-vt`, and for agent sessions `chat-transcript-scroll` with `chat-context-pill`, `chat-tool-summary-*`, `chat-load-older-btn`.
- **Terminal mode.** Run `$S/auto press '{"selector":"id:session-mode-vt"}'`. Keycaps (`keycap-esc`, `keycap-tab`, …) appear; do not press them in real sessions.
- **Back.** Run `$S/auto press '{"selector":"id:session-back-btn"}'`. Home returns.
- **Scratch send.** Press `fab-new-session`, snapshot the sheet, start a Shell session in a scratch cwd, open it, type `echo verify-<stamp>` into `session-composer` and press `session-send-btn`. The terminal shows the echoed line; then end the session (`exit`) and confirm its row moves to `已结束会话`.
- **Proof.** Snapshot + screenshot per step; for send, the terminal line as a second view.

## Gotchas

- Real sessions include the agent driving this run (it shows its own tool calls in `chat-activity-row`); never send, interrupt or change model/effort there.
- Observe mode (`settings-observe-default`, on by default) keeps opening a terminal from resizing the desktop PTY; leave it on.
- Transcripts stream in; wait for the element you assert, not a fixed sleep.
