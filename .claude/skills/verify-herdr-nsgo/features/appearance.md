# Appearance settings

The user picks light, dark or follow-system appearance in Settings; the whole app recolors at once and the choice survives a restart.

## Sub-features

- `appearance-dark` switches to dark and marks `暗色` selected.
- `appearance-light` switches back to light.
- `appearance-system` follows the OS appearance.
- `appearance-persist` stores the choice (`theme_mode`) and restores it on launch.

## How to get to it (user POV)

- Home → gear `设置` (`home-settings-btn`) → section `外观`.
- Instances tab → `设置` (`instances-settings-btn`); onboarding → `设置` (`onboarding-settings-btn`).

## Driving it with auto

Preconditions:

- Baseline launch (any data state); `doctor: OK`.

- **Open settings.** Run `$S/auto press '{"selector":"id:home-settings-btn"}'`. Snapshot shows `id=screen-settings` and `button "亮色" … id=theme-light selected` on fresh data.
- **Dark.** Run `$S/auto press '{"selector":"id:theme-dark"}'`. Snapshot shows `id=theme-dark selected`; screenshot shows dark surfaces.
- **Stored.** Run `jq -r '.["herdr-nsgo.prefs.v1"]' "$HOME/Library/Application Support/dev.herdr.nsgo.verify/storage.json" | jq .theme_mode`. Prints `"dark"`.
- **Survives restart.** Run `$S/cleanup --keep-data && $S/launch`, open settings again. `theme-dark` is still `selected`.
- **Light again.** Run `$S/auto press '{"selector":"id:theme-light"}'`. `theme-light selected`, stored `"light"`.
- **Proof.** `$S/auto snapshot > …/after.snapshot.txt` and `$S/auto screenshot …/after.png` after each switch.

## Gotchas

- `跟随系统` follows the Mac's appearance; don't change the OS setting to prove it, only that `theme-system` is selected and stored as `"system"`.
- Prefs are written right after the press; read storage after the step settles, not before.
