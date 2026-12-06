# Machines and home

A new user adds a herdr-core machine from onboarding or the Instances tab; once connected, Home lists every session of that machine and the machines it relays, grouped by state.

## Sub-features

- `onboarding` shows the first-run screen with the local public key command.
- `host-form` adds or edits a host (label, target, alt targets, user, key, password, fingerprint).
- `connect` brings an instance online and fills Home.
- `home-list` groups sessions (`运行中`, `就绪与空闲`, `已结束会话`) with instance pills.
- `instance-offline` the `保持连接` switch drops an instance without touching the machine.

## How to get to it (user POV)

- Fresh app → `添加 SSH 机器` (`onboarding-manual-btn`).
- Instances tab (`tab-instances`) → `手动添加实例` (`instances-add-btn`), or a card's `编辑` (`inst-edit-<id>`).
- Home tab (`tab-home`).

## Driving it with auto

Preconditions:

- Onboarding: `$S/cleanup && $S/launch`. Connected: `$S/cleanup && $S/launch --seed-local`.

- **Onboarding.** Snapshot shows `id=screen-onboarding`, the `ssh-ed25519 … herdr-nsgo` command and `onboarding-copy-key-btn`.
- **Open host form.** Run `$S/auto press '{"selector":"id:onboarding-manual-btn"}'`. A dialog `添加 / 编辑 SSH 实例` (`id=instance-form`) with `form-label`, `form-target`, `form-alt-targets`, `form-user`, `form-use-local-key` (checked), `form-password`, `form-privkey`, `form-fp`, `form-test-btn`, `form-save-btn`.
- **Save a host.** Type into `form-label` and `form-target`, press `form-save-btn`. Home appears with toast `已保存实例：<label>` and a pill `pill-inst-<label>`; `herdr-nsgo.hosts.v2` in storage holds the entry. An unreachable target shows `<label> 连接异常：…` and `home-reconnect-btn`.
- **Connected home (seeded).** Run `$S/auto wait '{"selector":"id:home-connecting-skeleton","gone":true,"timeout_ms":30000}'`. Snapshot shows `pill-inst-verify-local (N)` with N > 0, groups `home-group-working` / `home-group-idle`, rows `session-row-verify-local::<addr>`; relayed rows say `中继`.
- **Take an instance offline.** Instances tab, run `$S/auto press '{"selector":"id:inst-keep-verify-local"}'`. Card says offline and Home empties; press again to reconnect.
- **Proof.** Snapshot + screenshot of Home and of the instance card; the stored hosts JSON.

## Gotchas

- On macOS, typed text in the host form is still capitalized (`local` → `Local`, `root` → `Root`): the form asks for no capitals, but NSGo's macOS input does not honor `AutoCapitalize`. A typed SSH user or `local` target comes out wrong; the seed exists for this. On a phone the form types as it is.
- `local` targets run `hc connect` on this Mac; the SSH path needs a reachable host with this app's key authorized, which a run may not have: report it unreached rather than editing `~/.ssh/authorized_keys` without the user.
- Session counts change constantly; don't assert totals.
