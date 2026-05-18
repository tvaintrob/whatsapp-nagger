# TODO

Things to address after Epic 2 ships. Add new items as they come up; remove
items as they ship. Keep this file short — long-form planning lives in
`_bmad-output/`.

## Privacy (data-subject rights for group participants)

Goal: a normal user added to a group with the bot should be able to find out
what's stored, opt out of LLM processing, and delete themselves. Without
these, no amount of technical hardening lands as "trustworthy" because no
one knows to ask.

- **First-contact disclosure.** On auto-create of a new group, the bot posts
  a one-time message stating: it reads messages to manage tasks;
  conversations are processed by Google's Gemini API; member names + phone
  numbers + tasks are stored on the bot's server; to opt out type
  `forget me`; to leave the bot entirely, remove it from the group. Quiet,
  factual, one-time. Bilingual (en/he) per group's locked language; for the
  pre-language phase, bilingual.

- **`forget me` opt-out command.** A member typing "forget me" / "תשכח אותי"
  (or close variants — let the LLM detect intent) triggers: delete their
  `members` row, reassign or delete their pending tasks, mark their phone
  as opted-out in a new `opted_out` table so future messages from them are
  dropped at the messenger before reaching Gemini. Confirmation reply,
  then silence.

- **`what do you know about me` command.** Bot reads its own DB and replies
  with: the asker's member row, their tasks (pending + recently done), their
  gender, the date they were first seen. No LLM creativity here — render
  from raw DB rows.

- **`forget my history` (lighter than `forget me`).** Clears the in-memory
  conversation history for the calling group + agent kind. Doesn't delete
  the member or their tasks. Useful for "I said something private I'd
  rather you not remember."

## Privacy (architectural)

- **Minimize member data in the Gemini prompt.** Today every turn includes
  the full members list with names + phone numbers + gender. Reduce to:
  the sender + anyone @-mentioned in the current message + members
  referenced in the recent history window. Cuts what Google sees per turn.

- **Opaque IDs instead of phones in the prompt.** Assign per-request `m1`,
  `m2`, ... aliases; the bot keeps an in-memory id→phone map and translates
  tool-call args back. Gemini sees `whatsapp_id: m1` instead of
  `whatsapp_id: 972503344556`.

- **Vertex AI no-logging mode.** Switch from `generativelanguage.googleapis.com`
  (Gemini API — reserves rights to use prompts for product improvement) to
  Vertex AI with zero-day retention. Config-only change, no app rewrite.

- **Hash phones at rest.** Store `sha256(phone || salt)` in the members
  table; resolve back at the messenger boundary. Protects against anyone
  with `fly ssh` or a volume snapshot from cross-referencing the DB to
  real people. Disruptive — touches every member lookup site.

- **Redact phones from logs.** `[MSG] Liza Katz`, `dm: sent redirect
  sender=972525621756`, `auto-created group_id=...` all dump personal data
  into Fly's log infrastructure. Hash phones to short prefixes; truncate
  display names to first names; drop message body from log lines.

## Soon

- **Per-group sequence task IDs** — SQLite's autoincrement gives globally-unique
  task IDs across groups. Confusing UX (group sees "task #48" when they only
  have 3 tasks); also leaks information about other groups' activity. Add a
  `group_seq` column, backfill via row_number partitioned by group_id, expose
  group_seq as the user-facing "id".
  *(In progress, this session.)*

- **Member gender awareness** — Hebrew is heavily gendered. Bot replies use
  awkward slash-form ("פתח/י", "תסדר/י") because we don't track each member's
  gender. Add `members.gender` column (`m`/`f`/`unknown`/null), capture during
  onboarding ("how should I refer to you — masculine or feminine?"), pass to
  the LLM via system prompt so it picks proper conjugations. Same for the
  hardcoded nag DM Hebrew copy.

- **Clean Hebrew copy in hardcoded strings** — the onboarding closing message
  (`internal/agent/onboarding_agent.go` `completionMessage`) and nag DM
  (`internal/scheduler/scheduler.go` `runNagOnce`) are awkward. Have a Hebrew
  speaker (Liza) review and rewrite.

- **Delete stray `מאמאמצפה` row from prod** — inert leftover from before the
  phone switch (group_id `972548377976-1460381894@g.us`, no tasks). Roll into
  the next deploy as a one-line cleanup migration so we don't need
  start/stop/sftp choreography.

## When you're confident things are stable

- **Re-enable `auto_start_machines`** — disabled during the spam incident
  recovery; the machine no longer auto-wakes on traffic. Once Liza's family
  group is back online and a few days pass cleanly, flip it back in `fly.toml`
  (or via `fly machine update --autostart=true`).

## Backlog (no rush)

- **Story 1.1 — Litestream + `sqlite3` in Fly image.** Deferred from Epic 1.
  Would unlock `fly ssh` ad-hoc DB queries and continuous S3/R2 replication for
  point-in-time recovery. Currently we use `fly sftp` + local sqlite3, which
  works but is fiddly.

- **Per-group nag hour.** Today `NAG_HOUR` is a single global env (operator
  policy). Move to `groups.nag_hour` so each tenant picks their own.

- **Per-group `financial_enabled` toggle** — currently DB-only flip. Could
  expose a chat tool, but only for the operator (Liza). Needs a notion of
  "operator" baked into the schema.
