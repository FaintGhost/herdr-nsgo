# herdr-nsgo verification map

The maintained source for verifying herdr-nsgo's user-facing behavior on the macOS desktop build. Read this index, then use the matching feature file as the recipe. `S=.claude/skills/verify-herdr-nsgo/scripts`.

## Baseline preconditions

- `$S/cleanup && $S/launch --seed-local` (or plain `launch` for the no-host onboarding state), then `$S/doctor` reports `OK`, window `herdr-nsgo-verify`.
- With `--seed-local` the home screen lists this Mac's live herdr-core sessions under instance `verify-local` (relayed machines such as `kr`, `us-contabo` appear as `中继`).
- Never drive an instance this run did not launch.

## Driving conventions

- Prefer `id:` selectors; take them from `$S/auto snapshot`.
- Real sessions are read-only (SKILL.md › Safety rules). Mutations happen in the app's own data or in a scratch session you created and end.
- Restore what you change in prefs when a later recipe depends on defaults, or relaunch from `cleanup`.

## Proof and skip reporting

- Each run directory `.nsgo/verify/<stamp>-<feature>/` holds before/after snapshot + screenshot, the stored-value check, and `doctor.txt`.
- Report an entry point you could not reach with the command and the unmet precondition; never report it verified through another path.

## Feature entry contract

H1 title and one paragraph; then exactly `Sub-features`, `How to get to it (user POV)`, `Driving it with auto`, `Gotchas`.

## Features

- [Appearance settings](./appearance.md): light/dark/system theme, persisted.
- [Machines and home](./machines-home.md): onboarding, add/edit host form, connect, home session list.
- [Session view](./session.md): open a session, chat/terminal modes, scratch-session send.
- [Inbox](./inbox.md): attention and completed cards, mark read.
