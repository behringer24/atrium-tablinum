# Notifications

**Status:** built (see the [changelog](../../CHANGELOG.md)). This note records the decisions and their reasons.

Without notifications nobody is told anything: curators find waiting drafts only by asking, authors learn of an approval or a return only by looking, and an administrator sees a failing embedding service only when they open `admin_health`. For an organisation that works through an assistant this is a real gap, because the assistant is only consulted when somebody thinks of asking.

The first step is small on purpose: a few events, two ways to deliver them (a web hook and e-mail), one place that decides where an event goes. Anything beyond one global set of connections and events is left out.

## Principles

- **Off by default.** Without `notifications.enabled` in `config.yaml` nothing is sent and nothing is stored. Each connection is switched on by an instance admin, one by one.
- **A mail tells enough to prioritise, a web hook only points.** A message says that something waits ("3 drafts wait for review in the space Operations."). A mail goes to one person who may see what it names and lists below the heading each entry with its title, type, author, the person who caused the event and, for a decision, the review note; the text of an entry is never part of it. The footer tells the person to ask their assistant. A message to a web hook carries none of this, because its readers are a channel. Atrium is assistant-first: there is no page to link to, and the rights check happens when the person asks.
- **No metadata for people who may not see it.** A chat channel or a mailbox is another system with its own readers. A message to a web hook names a space only when an instance admin set that connection to (`space_names`); a mail goes to people who are curators or authors of the space, so it names it.
- **Never lose, rarely repeat.** An event is written in the same transaction as the change that caused it. Delivery is at least once, with retries; a receiver can drop repeats by the delivery id.
- **The connections stay in the configuration.** An address of a chat system is a secret (whoever knows it can post), and so is an SMTP password. Connections live in `config.yaml` as `${ENV_VAR}` references, never in the database, and no tool shows an address or creates or changes a connection. The tool only chooses among them.

## Events

| Event | When | Who is told (mail) |
|---|---|---|
| `draft_waiting` | an entry or a skill enters review (a new draft, an author's change after a return, an entry moved into or restored in a space with approval) | the curators and admins of the space, by their role; instance admins only when the space has no admin of its own (see below) |
| `draft_approved` | a curator approves a draft | its author |
| `draft_returned` | a curator returns a draft with a note | its author (the note is not part of the notice) |
| `item_received` | somebody sends an entry or skill to a personal space (see [sharing](../sharing.md)) | the owner of that space |
| `review_due` | the review date of an approved entry in a team space has come (checked by the periodic task, once for each review date) | the responsible person while they are active and may read the space; otherwise the curators and admins of the space, with the same fallback to the instance admins as for `draft_waiting` |
| `health_changed` | a check of `admin_health` goes from ok to failing or back | the instance admins |
| `task_failed` | a background task begins to fail or is held, or works again (not once per repeated run). Listed only where the running edition has tasks that report it (hook `BackgroundTasks` in `internal/edition`); the Community edition has none | the instance admins, and the admins of the space or collection the task works for |
| `member_changed` | a person is added to a team space, their role in it changes or they are removed (`space_add_member`, `space_remove_member`, the first members of a new space) | that person, never the other members or the admins of the space |
| `instance_admin_changed` | the instance admin right is granted or revoked (`admin_instance_admins`, offboarding) | the person, and the other instance admins |

- **Instance admins are told of a waiting draft only when the space has no admin of its own.** An instance admin is admin of every space without having been made one, and with several instance admins everybody would get every draft of every space. So the curators and admins by entry (also through a group or a space above) are told; the instance admins are told **all of them** if the space has no active admin of its own, so that nobody has to be named for it to work, and the mail reminds them to name one. An instance admin who is curator or admin of a space by an entry of their own is told like any curator. This holds for `draft_waiting` only: the instance admins are told of the health of the instance and of a change of the admin right as before. With the Pro switch for content separation an instance admin is not a curator of a space they are not a member of and is not told.
- **Nobody is told of their own action.** The person who caused an event is left out.
- **Locked and service accounts get nothing.**
- **Roles are looked up when the event is routed**, with the same code as every other right (`authz`), so groups, inherited roles and instance admins are respected.
- **Approvals in a personal space are not announced** to the sender: they have no access to the copy.
- **A change of rights is told to the person it is about**, not to the space: the other members have no business with somebody's role. The one exception is the instance admin right, which is the right to administer everything; the other instance admins are told too, so that nobody learns by chance that it changed hands.
- **Only entries of people are announced.** An entry of a group, the roles that come from a group, from the default role of a space or from a space above change the effective role of many people at once and are not worked out one by one. A mail names the role of the person's own entry.
- **Announced after the change, not inside it.** Unlike a draft, a change of rights is made by a store that does not share a transaction with the event. The event is written right after the change; if that fails the change stays and the failure is logged. The audit log remains the complete record.
- **A review date is announced once.** The periodic task looks for approved entries of active team spaces whose review date has come and which were not announced for that date (`documents.review_notified_for`), makes an event for each (at most 200 per run) and marks them in the same transaction. A new review date makes the entry due again, a restart or a second run tells nobody twice. Archived, expired and personal entries are left out. When notices are switched on for the first time, entries that are already overdue are announced, spread over the runs, and merged into one mail per person and space. A person can switch the kind off for themselves (`review_due`); a web hook gets only the count.
- Not in this step: a notice that a review date is coming soon (before it has passed), recording the last review as its own date, a feed of every change for other systems, and anything about logins or sessions.

## Connections

A connection is a web hook or an SMTP server, set in `config.yaml`:

```yaml
notifications:
  enabled: true
  allow_private_networks: false
  connections:
    - name: curators-chat
      type: slack            # slack | webhook | smtp
      url: ${SLACK_WEBHOOK_URL}
    - name: automation
      type: webhook
      url: ${AUTOMATION_URL}
      secret: ${AUTOMATION_SECRET}   # signs the body, webhook only
    - name: mail
      type: smtp
      host: mail.example.org
      port: 587
      tls: starttls          # starttls | tls | none (none for a server on this host only)
      username: ${SMTP_USER}
      password: ${SMTP_PASSWORD}
      from: atrium@example.org
```

Validation refuses a name that is not lower-case letters, digits, `-` and `_`, a name used twice, an address that is not HTTPS or carries a login, a Slack address that is not `hooks.slack.com`, a web hook secret under 16 characters, an SMTP connection without a sender or with a user but no password, and `tls: none` for a remote server.

**Which connections are used.** The build decides how many it uses; this edition uses one web hook (`slack` or `webhook`) and one SMTP connection, the first of each kind in the order of the file. The others may stay in the file; `admin_notifications` and `admin_health` say they are not used.

### What an instance admin chooses at runtime

The tool `admin_notifications` (instance admins):

- `get` lists the connections (name, type, state, events, mode, figures, last error), the events, and the connections that are not used. Never an address.
- `set connection=... events=[...] enabled=... mode=... digest_at=... space_names=...` needs `confirm=true` after the user was told the new values. A connection is on only with at least one event. The choice is stored in `notification_settings` and `notification_routes` and applies to the next notice, without a restart. It is audited as `admin_notifications_set`.
- `test connection=... confirm=true` sends a test notice (a mail goes to the caller's own address) and is audited as `admin_notifications_test`.

A connection without a choice sends nothing.

### Web hooks

- **`webhook`:** a JSON body with the delivery id (`id`), `type`, `created_at`, `instance`, `count`, `detail` (for a health check: its name and state), `message` and, if set, `space`. No titles. Headers `X-Atrium-Delivery`, `X-Atrium-Timestamp` and `X-Atrium-Signature: sha256=<hex>`, an HMAC-SHA256 of `timestamp + "." + body` with the secret. A receiver rejects old timestamps and repeated ids.
- **`slack`:** the format of a Slack incoming web hook, a single `text` field. No signature (Slack checks none); the address is the secret.
- Other chat systems (Teams, Mattermost) take the `webhook` form through their own automation.

### E-mail

- **Recipients come from roles, not from a list**, as in the table above. The address is the one the person logged in with. A mail has an HTML part (tables and inline styles, light colours of Atrium, no images and no scripts, with everything a person wrote escaped) and a plain-text part. Each kind of notice has a badge and an accent colour (review needed, approved, returned for revision, received, system health, access change, admin rights), and each mail ends with a suggested question for the assistant and the reason the person is told.
- **Mails about rights look different on purpose.** A change of roles or of the instance admin right is about who may do what, not about content, and it is the kind of notice that must not be mistaken for a review reminder. The mail opens with a solid band in its own colour (violet for a role in a space, crimson for the admin right) that says "about access, not about content", then the role before and after as two chips ("Reader -> Admin", "No admin right -> Instance admin"), a sentence on what the role allows, who changed it and when, and a line for the case that it was not expected (ask an admin of the space, or the audit log for the admin right). The subject begins with "Access change" or "Admin rights". A web hook says only that a membership or the admin rights changed and names nobody. The mail does not tell people to reconnect their assistant: a role is checked on every call, and an assistant that still shows an older tool list can reload the tools of the connector and start a new chat.
- **Instant or digest.** An instant notice waits one minute for more of its kind and goes out as one message. A digest goes out once a day at `digest_at` (UTC, default 08:00). Everything due for one person goes into one mail.
- **What a mail names.** A heading ("3 drafts wait for review"), the space and for each entry (up to 20, then "and n more") the title, the type (a knowledge type or skill), the author, who submitted, approved, returned or sent it, and the note of a decision. The subject carries the title when the mail is about one entry. Titles and notes are shortened, and header values are cleaned of line breaks. A mail about `health_changed` adds a status card with the last result of every check of the health watcher (a bar for how many are ok, then each check with its state and the first line of its detail or error), which is only sent to instance admins.

## Daily report

The events tell people that something happened or waits, one by one. The daily report is different: once a day a person gets one mail with the figures of the last 24 hours and of what waits, for their role. It is chosen apart from the events and is independent of them: a connection can send the report with no event on, and switching the report on changes nothing about the instant notices or the digest (which holds only the events of a person).

- **Choice.** Per mail connection, with `admin_notifications set`: `report` (on or off), `report_at` (time of day, UTC, default 07:00) and `report_empty` (see below). Web hooks have none: the report is for people, by role. Off by default.
- **Who gets what.** An instance admin gets the figures of the instance. Everybody else gets a part for each team space in which they are admin or curator: an admin the activity of the space, its review and its members, a curator only what concerns the review. A person with several roles gets one mail with a part for each space, so nobody is told twice. An instance admin is admin in every space and gets the instance part only; the instance part says what waits in all spaces.
- **The figures.** Counts from the audit log and from the tables: entries and skills new, changed, archived and deleted; drafts that wait and how long the oldest has waited; decisions (approved, returned); entries whose review date has passed; new accounts, changed roles, new or archived spaces; failing health checks, changes of health and notices that were given up; spaces that use at least 80 percent of a limit (from the quota store). Never a title, a text or the name of a person. Personal spaces are left out completely, as a number too: what happens there is nobody else's business.
- **How the server is (instance admins only).** The part of the instance admins ends with a block "System": how far the indexing is (sections with a vector of the configured model out of all sections, how many new ones wait, how many are of another model or being re-embedded), when each background task last ran and with what error, how much room Atrium takes and leaves (the size of the database with its three largest tables, from the catalogue and without reading any row; its change over the last days, from one value per day that the task `storage_sample` writes into `storage_samples` (400 days kept); and the free space and size of each disk named in `storage.disk_paths`, by default the file system the server runs on, shown as "Disk space (server)"), and what the licence says (edition, licensee, end of the term). The server hands these figures over (`Service.SetSystem`); the notifications know nothing about where they come from. The licence comes from the optional edition hook `LicenceReporter`; the Community edition has none and shows no line.
- **Rights at the moment of sending.** The delivery is made for everybody who is an instance admin or curator or admin of a space; what is in the mail is worked out when it is sent, with the effective roles of that moment (groups, inherited roles, locked accounts). Somebody who lost the role in between gets nothing. An instance admin sees the figures of the whole instance even when the Pro switch `admin_content_access` takes away the automatic access to content: the part holds counts, no content.
- **The period** is the 24 hours before the time of the report. A report is made once per day: the slot is claimed in `notification_settings.report_last`, so it holds with several instances, and a server that was down at the time makes the report when it is back, for the period of that day. Switching the report on, or moving its time, starts with the next occurrence of the time: a slot that has passed today is not made up for.
- **Nothing to report, nothing sent.** A report in which every figure is zero and nothing waits is not sent, and leaves no row behind. Nobody should get a daily mail that says that nothing happened: it teaches people to ignore the mails that matter. Something that waits (a draft, a review date that has passed) counts as content, because it is something to do. **The state of the server is no reason to send the report**: the block "System" is added when the report is sent for another reason and does not make it be sent. There are two exceptions. A licence that ends within 14 days, or has ended or does not apply, is something to act on and sends the report to the instance admins. So is a disk that is running low: less than `storage.warn_free_percent` (15) of it or less than `storage.warn_free_gb` (2) gigabytes free; both 0 keeps the figures informational. A database size or a disk that cannot be read is said so in the block and is no reason to send. The server measures only what it sees: Postgres has no function that tells the free space of its disk, and a managed service may have no limit at all, so for a database on another host the report shows its size and its growth, not its free space; a size limit entered by hand would not know what else fills a shared disk and is not offered. For an admin who wants the mail as a sign of life, `report_empty` sends it anyway, with the line "Nothing to report for this period." The events behave the same way by construction: they are only made when something happens, and a digest that is empty is not sent.
- **Try it.** `admin_notifications report` sends the report of the last 24 hours to the user's own address at once, also when it is empty.
- **Outbox.** The report uses the outbox: a delivery of the kind `daily_report` for each person, with the time of the report as its detail, retries and states as for the other deliveries. It is sent as a mail of its own, not merged with notices.
- **Not in this step.** A separate figure for drafts that were submitted again, a threshold for how long a review may be overdue, other times per role or per person, and reports to a chat channel.

## Personal choices

A person can switch notices off for themselves. What is evaluated lives here; how the choices are made is the business of the edition that offers it (the Pro edition has a tool for it), so the table `notification_choices` is read by every build and does nothing without rows.

- **A row means off, no row means on.** Nobody has a row at first, and a new kind of notice is on for everybody. A choice only reduces what a person gets: it never switches a notice on for somebody else and never gives access to anything. Who may be told is still decided by the role at the moment of sending.
- **What can be switched off:** everything (`*`), one kind of notice (an event or `daily_report`, which goes off as a whole: there is no choice of sections), and, for a waiting draft only, one space.
- **The floor:** a notice about the instance admin right (`instance_admin_changed`) cannot be switched off, for the person concerned and for the other instance admins. It is the signal that the power to administer everything changed hands.
- **The fallback comes after the choices.** For a waiting draft the instance admins are told only when the space has no admin of its own. An admin who switched the space off does not count as told, so the instance admins are told until somebody who is told is named. A draft does not wait unseen only because the one admin muted it.
- **At once, also for what waits.** The choices are read when an event is routed and again when a delivery is sent, so a choice made while a notice waits (a digest, a retry) takes effect at the send, and the delivery is dropped. The daily report is not made for a person who switched it off.
- **Counts, never names.** `admin_notifications get` says how many people have switched something off (`people_with_choices`), not who.
- **The line in the mail.** When the edition lets people choose, every mail ends with the line how to change what one is told ("Show my notification settings."). The Community edition does not have it.
- Rows go with the account and with the space (foreign keys).

## Outbox and delivery

Two tables are written by the changes and read by the delivery task:

- **`notification_events`**: `kind`, `space_id`, `subject_id`, `subject_kind`, `actor_id`, `recipient_id`, `detail`. No title, no text: an event names what happened by id; a mail looks up the facts (title, type, author, actor, note) when it is made, so a deleted entry or a renamed person shows as it is then.
- **`notification_deliveries`**: one row per connection, kind, space, recipient and detail. `status` is `pending`, `sending`, `sent` or `failed`; `count` is how many events were merged; `event_ids` are the first 20 of them, which a mail lists; `attempts`, `send_after`, `last_error`.

The job queue in `jobs` is not used: it has no time of the next attempt and no way to merge rows.

- **Emit.** `notify.Emit` writes the event inside the transaction of the change, next to the audit record, and writes nothing while notifications are off. An error rolls the change back, like the audit record. Changes of rights are the exception (see above).
- **Route.** A periodic task (every 10 seconds) turns new events into deliveries through a `Router`. The built-in router gives each connection that is on the events chosen for it. A new event is merged (`count + 1`) into a delivery of the same connection, kind, space, recipient and detail that has not been sent yet.
- **Send.** The same task claims due deliveries (`FOR UPDATE SKIP LOCKED`, a lease of five minutes so that a crash leaves them to be claimed again), sends them and marks them. Retries wait 30 seconds, 2 minutes, 10 minutes, 1 hour and 6 hours; after six tries a delivery is `failed`. `429` is honoured with its `Retry-After`. `404`, `410`, other `4xx` and `3xx` answers are not retried: the address was probably revoked. A web hook gets at most 20 calls per connection and run, so that a slow target cannot hold up the others.
- **Clean up.** Sent and failed deliveries and routed events are deleted after 30 days.

The `Router` is a small interface: it takes an event and returns the deliveries to make (connection, recipient, time). Emitting and delivery know nothing about how a connection was chosen, so the routing can change without touching either.

## Security

- **HTTPS only** for web hooks. The address is checked when the connection is made, on the address the name resolved to: loopback, private, link-local (which includes the metadata address of cloud hosts), shared address space and anything that is not a public unicast address are refused. Redirects are not followed and no proxy is used. A chat system inside the own network needs `notifications.allow_private_networks: true`, set knowingly.
- **Errors leak no address.** The text of a network error is cut down to its cause before it is stored or shown, because the address of a Slack web hook is its secret.
- **Limits.** Ten seconds to connect, fifteen for a call, the answer read only up to a few kilobytes and then dropped.
- **SMTP** needs TLS (STARTTLS or from the first byte, TLS 1.2 or newer) unless the server is on this host. A login is offered only over TLS or to a local server.
- **No tool creates or changes a connection.** Connections are a matter of the server's configuration, like the login providers. A tool that created them would let a stolen admin session send data to an address of the attacker's choice.
- **Visible when broken.** `admin_health` has a check `notifications`: it says how many connections are on and how many notices wait, and turns `degraded` when notices were given up in the last day or have waited more than 15 minutes with an error. `admin_notifications get` shows the same per connection. A broken connection never blocks the change that caused the event.
- **The support bundle** lists connection names and types, never an address or a secret.

## Where the code is

- `internal/notify`: events, the two tables, settings, the router and the delivery task, the web hook and SMTP senders, the health watcher.
- Emitting: the member and admin tools of `internal/mcp` (`notify_rights.go`), the write paths of `internal/docs` (store, update, move, restore, review, send), `internal/skills` (save, review, send) and `internal/share`.
- `internal/config/notifications.go`: the section and its validation; `internal/edition`: how many connections the edition uses.
- `internal/mcp/tools_notify.go`: `admin_notifications`.
- `cmd/server/main.go`: wiring, the periodic tasks `notifications` and `health_watch`, the health check.

## Not done, on purpose

- **Nothing beyond one global set of connections and events.** That is enough to make the review workflow live, and it is easy to explain.
- **No direct messages in a chat system.** That needs an app registration and more rights than a channel web hook. A channel addresses roles ("the curators"), which is what the first step can say.
- **No titles in a web hook.** A chat channel has other readers than the people of a space. Mails name titles because each goes to one person who is curator, author or owner by role.
- **No inbound web hooks and no feed of every change.** Those belong with the interface for other systems (see the roadmap).
- **No push to the assistant.** An MCP client reads when it asks. `whats_new` stays the way to catch up.
