# Inbox

The 待办 tab gathers what needs the user across instances: approvals waiting, errors, and finished tasks; finished ones can be opened or marked read.

## Sub-features

- `inbox-list` attention cards (`attention-card-*`) and the completed bucket (`inbox-completed-bucket`, `complete-card-*`).
- `inbox-filter` search by session, directory or instance (`inbox-search`).
- `inbox-read` `已读` per card and `全部已读` (`inbox-mark-all-read`), stored locally.
- `inbox-open` `查看结果` opens the session.

## How to get to it (user POV)

- Bottom tab `待办` (`tab-inbox`, label shows the count, e.g. `8 待办`).

## Driving it with auto

Preconditions:

- `$S/launch --seed-local`; at least one completed card exists (it depends on the user's machines).

- **Open.** Run `$S/auto press '{"selector":"id:tab-inbox"}'`. Snapshot shows `id=screen-inbox`, `inbox-refresh-btn`, `inbox-search`, cards.
- **Filter.** Run `$S/auto type '{"selector":"id:inbox-search","text":"<word from a card>","clear":true}'`. Only matching cards remain.
- **Mark read.** Run `$S/auto press '{"selector":"id:complete-dismiss-<key>"}'`. The card leaves and the tab count drops by one; this is the app's local ack (`herdr-nsgo.done.ack.v1`), nothing is sent to the machine.
- **Open result.** Run `$S/auto press '{"selector":"id:complete-open-<key>"}'`. `screen-session` for that key (read-only).
- **Proof.** Before/after snapshots and the tab label.

## Gotchas

- Attention cards for approvals have allow/deny buttons that act on the user's real agents: never press them. Prove approval flows only on a scratch session you created.
- With no completed or attention items the recipe reports the precondition unmet; don't fabricate one.
