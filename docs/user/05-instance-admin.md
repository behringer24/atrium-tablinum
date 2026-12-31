# Atrium for instance admins

An **instance admin** runs one Atrium instance for the whole organisation: creates and structures spaces, decides who may log in, looks after users and groups, sets the context that tells assistants what Atrium contains, watches the audit log and keeps the system healthy. This guide assumes you know the guides for [everyday use](01-user.md), [authors](02-author.md), [curators](03-curator.md) and [space admins](04-space-admin.md).

The first instance admins are set in the server configuration (`auth.bootstrap_admins`, a list of e-mail addresses). Instance admins can then give the right to other people with `admin_instance_admins` (see [Instance admins](#instance-admins)), for example to the management of a small company. Because the role is powerful, keep the group small, never use a shared account and use accounts with multi-factor authentication at your identity provider.

## Contents

- [What instance admins can and cannot do](#what-instance-admins-can-and-cannot-do)
- [Setting up a new instance](#setting-up-a-new-instance)
- [Spaces](#spaces)
- [Users, groups and logins](#users-groups-and-logins)
- [Leavers: offboarding](#leavers-offboarding)
- [The context for assistants](#the-context-for-assistants)
- [Quotas](#quotas)
- [Governing skills](#governing-skills)
- [Collections](#collections)
- [Sending between users](#sending-between-users)
- [Notifications](#notifications)
- [Audit log and monitoring](#audit-log-and-monitoring)
- [Operating the system](#operating-the-system)
- [Security responsibilities and incidents](#security-responsibilities-and-incidents)
- [Routines](#routines)
- [Troubleshooting](#troubleshooting)
- [FAQ](#faq)

## What instance admins can and cannot do

**Can:**

- Act as **admin in every team space**: read, review, change, delete and manage members everywhere (source: `internal/authz`, an instance admin gets the admin role in all active team spaces).
- Use the **`admin_*` tools**: create, change, archive, restore and delete (empty) spaces; list users; lock and reactivate; grant and revoke the instance admin right; manage local groups; read the rights report; end a user's logins; manage the login allowlist; set the assistants' context and the names of the instance; query the audit log; set storage limits (quotas); check health.
- **Publish skills of risk class C**, **delete skills** in team spaces, and review and release their **own** skills (the audit marks it `self_approved`).
- See and restore **archived team spaces**.
- Create and manage the **collections** of every team space, as their admin ([Collections](#collections)).

**Cannot:**

- **Read personal spaces.** Not their content (entries, skills, collections), not in the audit log, not through any tool. Admin tools show only counts, sizes and dates. This is deliberate and a promise you can make to employees.
- Bypass the audit log. Admin actions are recorded.
- Read the database or the server's secrets through Atrium. People with direct access to the database or backups can technically read everything; that is an operations question (see [Operating the system](#operating-the-system)).

**Not tools, but your job:** server configuration, TLS and proxy, backups, updates, and the identity provider setup. These are described in the technical documents ([deployment](../deployment.md), [login and OAuth](../auth.md), [embedding](../embedding.md), [releases](../release.md)).

## Setting up a new instance

A checklist for the first days. The installation itself, step by step, is in [Installing Atrium](00-installation.md); the technical reference is in the [README](../../README.md) and [deployment](../deployment.md).

1. **Install and verify.** Follow a deployment variant (bundled nginx, your own proxy or a tunnel). Check `https://<domain>/healthz` and `/readyz`. Set `instance.trusted_proxies` correctly: the limits per address depend on it.
2. **Identity provider.** Configure Google, Entra or another OIDC provider and the allowed domains, addresses or tenants (with the shipped `config.example.yaml` the domain is `ATRIUM_ALLOWED_DOMAIN` and the Google credentials are `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` in `.env`). Test a login. Use `admin_allowlist` later to extend the list without a restart.
3. **First admin login.** Log in with an address in `auth.bootstrap_admins` (`ADMIN_EMAIL` in `.env` with the shipped configuration). Connect an assistant and ask *"Which Atrium spaces exist and what is my role?"*
4. **Check health.** *"Show the Atrium health."* (`admin_health`): database, embedding service, jobs and tasks. The TLS certificate is not checked by Atrium; monitor its expiry at the proxy.
5. **Set the context** that tells assistants what Atrium is for ([below](#the-context-for-assistants)).
6. **Create the first spaces** and add members ([Spaces](#spaces)). Start small: one open "Company handbook" space and one or two team spaces with approval.
7. **Appoint curators** (two per space) and space admins.
8. **Pilot.** Let a few people try it, collect questions, then roll out with the [everyday-use guide](01-user.md).
9. **Backups.** Schedule `scripts/backup.sh` and test a restore into an empty database once.
10. **Tell people the rules**, including that personal spaces are private but are deleted after a deadline when someone leaves and that team knowledge has to be moved out before the last day (see [Offboarding](../offboarding.md); agree this with your data protection officer and, where applicable, the works council).

## Spaces

### Creating a space

*"Create a space 'support' called 'Support' with the description 'Solutions to customer inquiries', approval required, readable by everybody logged in. Make anna@example.com admin and the group 'support-leads' curator."* (`admin_create_space`)

| Setting | Meaning |
|---|---|
| `slug` | Short identifier: lower case letters, digits, hyphens (2 to 63 characters) |
| `name`, `description` | Shown to users; the description appears in assistants' instructions |
| `require_approval` | Entries from authors and curators are drafts until a curator approves; a curator may release their own. Only admins' entries (and yours) are approved at once |
| `default_role` | `reader` or `author` gives that role to **every logged-in user**; empty means members only |
| `members` | Initial users or groups with roles |

### Structuring spaces

- **Few, clear spaces** beat many small ones. Group by audience and by who curates: "Company handbook", "Engineering", "Support", "HR policies".
- **Open spaces** (default role reader) for knowledge everybody may read. **Members-only spaces** for sensitive material.
- **Approval** for spaces where wrong content would be costly (policies, legal, support answers). Without approval, authors publish directly.
- Write **descriptions** that tell an assistant when to look there ("Support: solutions to customer inquiries"). At most 20 readable spaces appear in the instructions a user's assistant receives.
- **Skills live in spaces** too. A space for company-wide skills with strict curation ("Company skills", a few curators, approval on) makes governance easy.
- Plan **two curators** and one admin per space from the start.
- The instruction text lists at most 20 team spaces and 25 released skills per user, so keep the number of spaces and skills in check.
- `spaces.default_space_by_group` in `config.yaml` can map an identity-provider group name to a default space for saving; it only selects among spaces the user may write to.

### Spaces below other spaces (Pro)

With the Pro feature `space_hierarchy`, team spaces can be arranged in a tree, for example company, department and team, with `admin_space_parent` (also for the space admins of the spaces concerned). Memberships flow down and the nearest entry wins: an entry in a space overrides what the space above gives, and `inherit_members=false` closes a space for the members of the space above. Details, rules and limits are in [Atrium Pro](../pro/pro-edition.md#spaces-below-other-spaces). Things to decide before you build a tree:

- **The top of a tree is powerful.** An admin of a space is admin of every space below that inherits, and reads its content. Put sensitive spaces (management, HR) either at the top of their own tree or switch the inheritance off for them.
- **Keep the tree shallow.** At most five levels are possible; two or three are usually enough.
- **Archive and delete:** archiving a space does not cut the access to the spaces below; a space with sub-spaces cannot be deleted.
- **Check the result with the [rights report](#rights-report)**, which shows the inherited holders with their origin. `space_members` and `space_contacts` show them as well, the space admins of a space seeing the name of a space above only if they can see that space.
- **When the licence ends,** the arrangement keeps working and only changes that narrow rights remain possible.

### Changing, archiving and restoring

- `admin_update_space` changes name, description, approval and default role. Changing the description needs your confirmation after the new text was shown, because it reaches every user's assistant. Existing entries keep their status when you switch approval on or off.
- `admin_archive_space` hides a whole space from everybody but instance admins; the content is kept. `admin_restore_space` brings it back.
- `admin_delete_space` removes an **empty** team space for good, with its members, default role and quota settings. A space that still holds an entry of any state (archived ones included), a skill, a collection or a space below it is refused: move or delete the content first, or archive the space instead. It needs `confirm=true` and cannot be undone; the audit log keeps slug and name (`admin_delete_space`).
- Personal spaces are not listed here and cannot be archived through these tools.

## Users, groups and logins

### Who may log in

The base list comes from `config.yaml` (allowed domains, addresses, tenants). Extend it at runtime with `admin_allowlist`: `list` shows all entries (`config` entries are read-only, `admin` entries are yours), `add` and `remove` change the admin entries (domains, single addresses, Entra tenants, optionally for one provider) and need your explicit confirmation of exactly that entry. Public mail domains such as gmail.com are refused: add single addresses instead. Refused logins appear in the audit log as `login_denied` with provider and reason.

### Users

*"List the Atrium users."* (`admin_list_users`) shows each user with status, last login and, for personal spaces, only the number of entries, size and last change.

A user appears after their first login; someone must have logged in once before they can be added to a space.

### Instance admins

The instance admin right has two sources, and `admin_instance_admins` shows both:

- **`config`:** the addresses in `auth.bootstrap_admins`. This right cannot be removed through a tool, so it is the way back in if somebody else's account is lost or misused. Change it in the configuration and restart.
- **`granted`:** given through the tool. *"Make maria@example.com an instance admin."* (`grant`, after your confirmation) works for an active user who has logged in once. *"Take the admin right from maria@example.com."* (`revoke`, after confirmation) removes it again. Both are recorded in the audit log (`admin_grant_instance_admin`, `admin_revoke_instance_admin`).

*"Who is an instance admin?"* (`list`) shows each admin with the source, the status and the last login. Check it from time to time.

What to know:

- **An instance admin is admin in every team space**, including spaces created later, and can use all `admin_*` tools. Personal spaces stay closed to them. Grant the right to as few people as needed; in a small company that is typically the management plus the person who runs the system.
- **You cannot revoke your own right**, nor a right from the configuration. Another instance admin revokes yours.
- **A granted right takes effect for the tools when the person's assistant reloads its tool list** (assistants read it once per connection; the person can reload the tools of the connector in the assistant's settings and open a new chat, no reconnect needed); a revoked right ends at the next call. With [notifications](#notifications) switched on, the person and the other instance admins are told by mail when the right is granted or revoked.
- **Offboarding removes a granted right** (`admin_offboard_user`), so reactivating an account does not bring it back. A locked account cannot be granted the right.
- This right always carries both: the content of all team spaces and the operation of the system. The Pro edition can separate them ([Atrium Pro](../pro/pro-edition.md#separating-content-from-operations)).

### Service accounts (Pro)

Tools that work on their own (a script, a CI job that keeps a repository's Markdown files up to date in Atrium) use a **service account** with a token, not a person's login. You create the account and its token on the server with a command (never through an assistant, so that the secret does not end up in a chat), give it a role in a space with `space_add_member` (its address is `name@service.invalid`, and its role is capped at curator), and manage it afterwards with `admin_service_accounts`: list the accounts and tokens, lock and unlock an account, revoke a token, name another responsible person. Service accounts do not count against the user limit and are never instance admins. The whole procedure, the sync of a Git repository and what happens when the licence ends are in [Connecting other systems](../pro/service-accounts.md).

### Knowledge pipelines (Pro)

A pipeline keeps a collection up to date from a database of another system (MySQL, MariaDB, PostgreSQL, or one behind Metabase). The person who runs the server sets up a second program, the worker, with the connections; you release a connection to the spaces that need it, with named tables or all it has (`admin_pipeline_connections`, action `grant` adds tables, `revoke` takes some or all back), and the admins of the collections there design, preview and approve their pipelines in the chat (`admin_pipelines`). You can do that too, and you see and operate all pipelines. **A release is a decision about data:** the admins of the space can then read everything in the released tables but the blocked columns. Choose the event `task_failed` in the [notifications](#notifications) to be told of failed and held runs; without it look at the list of the pipelines regularly. Space admins can also compute new collections from their existing ones (internal pipelines); that needs no release. An example with both roles: [the whole way](../pro/knowledge-pipelines.md#from-a-source-to-a-statistic-the-whole-way). Everything else is in [Knowledge pipelines](../pro/knowledge-pipelines.md).

### Groups

Local groups (`admin_groups`: `list`, `create`, `rename`, `delete`, `add_member`, `remove_member`) let you give a role to a set of people at once, for example "support-team". Groups from the identity provider are visible but read-only, and are not yet synchronised from the login token. Deleting a group needs your confirmation.

### Rights report

*"Show me the rights report."* (`admin_rights_report`, read-only) lists on one page who holds which role where: the instance admins and whether they read the content of all team spaces, and for every team space its default role (reader or author for everybody logged in, none for members only), the approval setting, and every user and group with its role, highest first. Locked accounts are marked as former. A space that sits below another one (Pro) also shows its parent, whether it inherits, and the **inherited** holders with the space each comes from; an admin who is only inherited counts, so the space is not reported as having none. Under a space come its **collections whose rights differ from it** (Pro: members of their own, or closed to the members of the space), with their own holders. Below it come hints, for example a space without a space admin, a group that holds the admin role, an admin that is inherited from the space above, a collection closed to its space without an admin of its own, or a space open to everybody. The hints are things to look at, not errors. Personal spaces are not part of it. Use it for the access review and after bigger changes; it shows the configuration of your instance, which the checks in the code cannot.

### Sessions

- `admin_revoke_sessions` ends all logins of a user at once (account stays active; they log in again). Use it when an access is suspected of misuse.
- `admin_revoke_all_sessions` ends the logins of **all** users, yours included, and needs `confirm=true`. Accounts stay active; every assistant logs in again and is allowed again by its user (see [Allowing new clients](#allowing-new-clients)). Use it when tokens may have leaked and the scope is unclear; remove the source of the leak first. It does not touch a static token of a `dev_mode` setup.
- Users end their own with `revoke_my_sessions`. Sessions last at most 90 days (`auth.session_max_age`); access tokens one hour, refresh tokens 30 days.
- A locked account loses access immediately, even with a valid token: users are checked live on every request.

### Allowing new clients

Anybody can register a client (an assistant's connector) under any name, within the return addresses your instance allows. So that nobody connects one unnoticed, every user is asked once per client: after the login at the identity provider a page shows the name the client gave itself, the address it sends the user back to and the account, with the buttons Allow and Deny. Nothing is issued before the answer, and the answer is remembered for that user and client, so the next login of the same client asks nothing. Users who log in again with an assistant they already use are asked once after an update that brought this page; logins that are already running are not touched.

- **Brief your users:** allow only a connection you started yourself; if the question is unexpected, deny. The name is the client's own choice and no proof of who it is. The address it sends the user back to is the better sign, and it can only be one of the addresses in `auth.allowed_redirect_uris`, so keep that list short.
- **Cutting a client off makes it ask again:** ending a client's sessions (`revoke_my_sessions`), all sessions of a user (`admin_revoke_sessions`, offboarding) or of everybody (`admin_revoke_all_sessions`), and the detection of a reused refresh token also forget the consent. After `admin_revoke_all_sessions` every user allows their assistants again at the next login.
- **Look at it in the audit log:** `client_consent` and `client_consent_denied` with the client id, the name it gave and the host it sends the user back to. Many denials, or a client name you do not know, are worth a look (*"Who allowed a client this week?"* with `action: client_consent`).
- There is no setting to switch the page off.

### Account linking

By default a login with a second provider and an already used e-mail address is refused. `auth.link_accounts_by_email: true` lets it take over the account, including an instance admin; use it only if all providers deliver verified e-mails. Each link is logged as `account_linked`. An address the identity provider does not vouch for (no `email_verified`) is never linked and never creates a `bootstrap_admins` account. Entra sends no such claim; set `email_trusted: true` on an Entra provider only for a tenant without guests and without self-editable mail attributes (see [login and OAuth](../auth.md)).

## Leavers: offboarding

The full procedure and the data protection notes are in [Offboarding](../offboarding.md). In short:

1. **Before the last day:** the person moves what belongs to the team out of their personal space.
2. **Lock:** *"Offboard anna@example.com."* (`admin_offboard_user`, after confirmation). The account is locked at once, all tokens are revoked, handoffs are deleted, a granted instance admin right is removed. The personal space stays private; you see counts and the deletion date.
3. **Hand the content on:** in the Community edition a personal space cannot be handed on by an admin, so ask the person to move what belongs to the team before the last day, or lengthen the deadline of step 4. The Pro edition adds guided help for it ([Atrium Pro](../pro/pro-edition.md#guided-offboarding)).
4. **Deadline:** personal spaces of locked accounts are deleted, with their collections, after `spaces.personal.retention_days_after_offboarding` days (default 30). `admin_reactivate_user` lifts the lock again and ends the deadline.
5. **Responsibilities:** entries that name the person as responsible keep the name, marked `former`, until somebody takes over. A curator or the author changes the responsible person entry by entry (`update_knowledge` with `owner`); the Pro edition can hand them all on in one step.

**What stays after a lock.** Nothing is deleted: the account stays, entries keep their author, versions keep who changed them, and memberships stay so that a reactivation restores them. The locked person has no rights at all, and `space_members` and `space_contacts` mark them `former` so that nobody is sent to ask them.

Document the decision for each leaver and prefer to involve a second person.

## The context for assistants

When an assistant connects, Atrium sends it a text (the MCP instructions): the base text, **your context**, and the names and descriptions of the spaces the user may read. Assistants read the first lines most carefully, so say clearly what Atrium is for and when to search it.

*"Show the Atrium context."* / *"Set the Atrium context to: This is where Example Corp's company knowledge lives: policies, processes, product and customer knowledge. Anyone asking about it searches this store first."* (`admin_context`: `get`, `set`, `clear`)

- At most 2000 characters. `set` and `clear` need your confirmation after the old and the new text were shown.
- It applies to **new connections**; chats already open keep their old instructions.
- It reaches **everybody's** assistant. Write it yourself, do not take text from entries or messages. Changes are in the audit log with old and new text (`admin_context_set`, `admin_context_clear`).
- A clear sentence with a trigger ("for questions about X, search first") works better than a list.

Descriptions of spaces carry the subject scoping; the context carries the general rule.

### Names of the instance

Assistants also learn two names: the **short name** users say in a chat ("save that in Atrium") and the **organisation** the store belongs to. They appear in the instructions and in the tool descriptions. The first start takes them from the configuration (`instance.short_name`, `instance.organization_name`, normally set in `.env` as `ATRIUM_SHORT_NAME` and `ATRIUM_ORGANIZATION_NAME`); after that the database holds them, and editing the configuration changes nothing.

*"Show the names of this Atrium."* / *"Call this Atrium 'Atrium Firma' and the organisation 'Example Corp'."* (`admin_instance`: `get`, `set`)

- At most 40 characters for the short name and 100 for the organisation, one line each. `set` needs your confirmation after the old and the new names were shown.
- It applies to **new connections**; open chats pick it up when they reconnect. No restart.
- Changes are in the audit log with old and new names (`admin_instance_set`). The product name ("Atrium Tablinum") is not changeable here.
- Give each instance its own names if people connect one assistant to several instances (for example a private and a company Atrium). Otherwise "save that in Atrium" is ambiguous, and the assistant has to guess or ask.

## Quotas

Every space has storage limits, so that one user or one team cannot fill the database, and a flood of drafts cannot bury a curator's queue. There are eight, and `0` always means unlimited:

| Limit | Counts | Default personal space | Default team space |
|---|---|---|---|
| `documents` | knowledge entries (drafts included, archived not) | 500 | 5000 |
| `bytes` | bytes of entries and handoffs | 10 MB | 200 MB |
| `skills` | skills (archived ones included) | 50 | 300 |
| `skill_bytes` | bytes of skill files over all versions | 5 MB | 50 MB |
| `skill_versions` | versions of one skill | 100 | 100 |
| `collections` | collections of the space (archived ones included) | 10 | 50 |
| `objects` | records in all collections of the space together | 50,000 | 1,000,000 |
| `object_bytes` | bytes of these records (fields and extra) | 50 MB | 1 GB |

The defaults come from `config.yaml` (`spaces.personal`, `spaces.team`, `skills`, `collections`) and apply to a fresh instance. You change them **at runtime, without a restart**, with `admin_quotas`; a change applies to the next write and survives a restart.

**Four levels, the most specific wins**, each field on its own:

1. **`user`**: one user's personal space, for example a power user who needs more room.
2. **`space`**: one team space.
3. **`personal_default`** and **`team_default`**: all personal spaces, all team spaces.
4. **`config.yaml`**: the built-in default.

What you do:

- *"Show the Atrium quotas."* (`admin_quotas action=get`): the two defaults with where each value comes from (`config` or `runtime default`).
- *"Show the quota of anna@example.com."* / *"Show the quota of the Support space."* (`scope=user` / `scope=space`): the effective limits, the source of each (`user`, `space`, `runtime default`, `config`) and the current **usage**.
- *"Raise the limit for anna@example.com to 2000 entries."* (`action=set scope=user documents=2000`, after your confirmation).
- *"Allow the Support space 20000 entries."*, *"Set the default for all team spaces to 10000 entries."*, *"Make the Engineering space unlimited for skill files."* (`0` = unlimited).
- *"Allow the Sales space 2,000,000 records in its collections."* (`scope=space objects=2000000`).
- *"Remove the override for anna."* (`-1` on a field inherits the next level again).

Every change is recorded as `admin_quota_set` with scope, target and the old and new values. Space admins see the limits and usage of their space with `space_members` and ask you for more room.

Things to know:

- A limit blocks **new** content: lowering it below the current usage does not delete anything, it only refuses further writes.
- A user's limit applies to their **personal space** only. Team content is limited per space, not per author.
- A user who hits a limit gets a message with the limit and the hint to ask an instance admin. A good routine is to check `admin_quotas` for the spaces that fill up, before people notice.
- Moving an entry or merging a leaver's space into a successor's checks the **target's** limits.

## Governing skills

Skills are the highest-trust content in Atrium: assistants follow them. Your role in governing them is set by these rules (details in [Skills](../skills.md)):

- **Class C skills** (critical actions such as deploy, delete, send data out) can be published only by you. Review them with extra care: read every file, check each step needs the user's confirmation, and consider a second admin's opinion before you publish.
- **Delete** a skill for good only when nothing else suffices (`delete_skill`); archive or block first. The audit log keeps name, versions and digests.
- **Self-approval:** you may release your own skills; the audit marks it. Avoid doing so for anything others use. Prefer a second reviewer.
- **Who may be curator** decides how careful the review is. Appoint people who understand the subject and the risk, and brief them with the [curator guide](03-curator.md).
- **Configuration** in `config.yaml` (`skills:`): `allow_self_approval` (default off, only for tiny installations). The storage limits for skills are quotas, see [Quotas](#quotas).
- **Moving** a skill to another space copies only the newest released version as a draft for the target's curators; nothing carries its release along. `move_skill` is for curators; you can do it too.
- **Personal skills** are private and released by the owner alone. Skills in a personal space are deleted with it when the deadline after offboarding passes.
- **Skills shipped with Atrium:** the repository folder `skills/` holds `knowledge-ingest` (file a source as entries) and `knowledge-lint` (check a space). Atrium never installs them by itself. To offer them, store each folder with `store_skill` in a space everybody reads, have a curator review it as class B and release it; after an update of Atrium store the new files as a new version. Details in [skills/README.md](../../skills/README.md).
- **Distribution:** assistants load skills through the tools in every client. A client that supports the MCP skills extension (SEP-2640) can load them natively; a ZIP export of a released version is available at `/skills/export/<space>/<skill>`. Which clients use the extension has to be tested per client; the audit log shows which route a client takes (`via`).

Watch the audit log for `skill_publish`, `skill_approve` with `self_approved`, `skill_block`, `skill_move_*` and `skill_delete` (see below).

## Collections

Collections are named sets of records with typed fields (partners, an IT inventory, software licences, products) that assistants query exactly: complete lists, counts and sums. They belong to a team space or to a personal space and take their rights from there; the same roles, the same login and the same audit log apply as for entries. The tools are `list_collections`, `describe_collection`, `query_objects`, `write_objects`, `import_objects`, `export_objects` and `manage_collection`; how space admins design collections is in the [space admin guide](04-space-admin.md#collections), and the full reference is [Collections](../collections.md).

What it means for you:

- **You are admin of every team space and so of its collections.** You create, change, archive and delete them like a space admin. Prefer to leave the design to the space admins, who know the data.
- **Members of their own (Pro).** With the feature `space_hierarchy` a collection of a team space can have members of its own and can be closed to the members of its space; you stay its admin (as a member only when the content separation is on). The [rights report](#rights-report) lists such collections under their space. Details in [Atrium Pro](../pro/pro-edition.md#collections-with-members-of-their-own).
- **Personal collections are invisible to you.** A collection in a personal space belongs to its owner alone, like everything there. Its address is random, so that it tells nobody that it exists; no tool shows it to you, and the audit log shows only "personal space" with time and action. It is deleted with the personal space when the deadline after offboarding has passed. A personal space handed on at offboarding (Pro) takes its collections along: into the new team space, or into the successor's personal space.
- **Spaces.** Archiving a space hides its collections as well, and a team space that still holds a collection cannot be deleted.
- **Relations.** Records, collections and entries can be linked with typed relations (`list_relations`, `manage_relations`; [Relations](../relations.md)). They follow the same roles: whoever may change the source links it, only those who read both ends see it, and a relation may start in a personal space and point to team content but never point into a personal space; only the owner sees such a link, so you never see a relation with an end in a personal space. There is nothing to configure; the limits are fixed (500 relations per source, 100 per call).
- **Export.** `export_knowledge` takes the collections of every exported space along that you administer (you are admin in every team space), each as JSON with schema and manifest, and the relations that start in the space in `relations.json`. One collection on its own, also as CSV for a spreadsheet, is exported with `export_objects` by its admins, through a ten-minute, single-use link like the export of entries ([space admin guide](04-space-admin.md#exporting-records)). The database backup holds all collections.

### Settings in config.yaml

The section `collections` in `config.yaml` holds the limits and switches. A change needs a restart; the counts per space can also be changed at runtime with `admin_quotas` (see [Quotas](#quotas)).

| Setting | Default | Meaning |
|---|---|---|
| `team_max_collections` / `team_max_objects` / `team_max_bytes` | 50 / 1,000,000 / 1 GB | defaults per team space, for all its collections together |
| `personal_max_collections` / `personal_max_objects` / `personal_max_bytes` | 10 / 50,000 / 50 MB | defaults per personal space |
| `allow_iban_fields` | `false` | lets admins mark a text field whose values may be IBANs (see below) |
| `max_upload_bytes` | 100 MB | one CSV file sent to a one-time upload link |
| `max_part_bytes` | 1 MB | one part of a CSV sent through the chat |
| `max_import_rows` | 500,000 | rows of one import |
| `upload_link_ttl` | 15 minutes | how long an upload link works (once) |
| `import_ttl` | 24 hours | after this, an import that was not committed is deleted |
| `max_page_size` / `max_groups` / `query_timeout` | 1,000 / 10,000 / 15 s | records per page, groups of an aggregate, time limit of one query |
| `export_timeout` | 30 minutes | how long one download of `export_objects` may take; it reads all its records in one snapshot of the database while the file is sent |
| `undo_days` | 14 | days the state before the last migration of a collection is kept for an undo; `0` = no undo |
| `max_field_indexes` / `max_field_indexes_total` | 5 / 100 | indexes on fields per collection and for the whole instance (see [Indexes on fields](#indexes-on-fields)); `max_field_indexes: 0` switches them off |
| `slow_query` / `index_hint_min_records` / `index_hint_min_queries` | 1 s / 10,000 / 5 | when admins are told that an index would pay off: queries slower than `slow_query` (or stopped at `query_timeout`) that sort by one field or pick out at most one in ten records by it, at least `index_hint_min_queries` of them in 14 days, in a collection of at least `index_hint_min_records` records |

For the counts, `0` means unlimited. A record holds at most 256 KB; that is not a setting.

### Limits per space

The three counts are quotas like the others: *"Show the quota of the Sales space."* (`admin_quotas`) shows `collections`, `objects` and `object_bytes` with their usage, and you change them for all team spaces, all personal spaces, one space or one user, without a restart. They count all collections of a space together, archived ones included. A write or an import that would go over a limit is refused with the limit and the hint to ask an instance admin; space admins see the limits and the usage of their space with `space_members`.

### IBAN fields

`collections.allow_iban_fields: true` (off by default, restart after the change) lets admins mark one text field of a collection as an IBAN field (`allow_iban`), for example for the bank details of partners. IBANs are then accepted in such fields only; every other field, every value in extra and every entry keeps refusing them, and card numbers and credentials are refused everywhere. The mark is a check of values, not a right: whoever reads the collection reads the field. Switch it on only after your organisation has decided that bank details belong in Atrium. If you switch it off again, IBANs are refused in those fields too: values already stored stay, but a record that holds one can no longer be changed until the IBAN is removed. Every later schema change of such a collection has to drop the mark, and dropping it migrates the records: it is applied only once no record holds an IBAN any more.

### Indexes on fields

Admins of a collection can set an **index** on a field (`manage_collection` with `index`). It works like the index of a book: queries that compare the field by range or sort by it read only the records they need instead of all of them, which matters from tens of thousands of records on. An index changes no record and no answer, only the speed; it costs disk space (about the size of the field's values) and a little time on every write. Atrium counts slow queries per field and tells the admins of a collection when an index would pay off, and when one has not been used for 30 days; the space admin guide explains it to them in plain words ([Making queries fast](04-space-admin.md#making-queries-fast-indexes)), the reference is [Collections](../collections.md#indexes).

What concerns you:

- **Limits.** `max_field_indexes` (default 5 per collection) and `max_field_indexes_total` (default 100 for the instance) bound the disk space and the write cost. With `max_field_indexes: 0` nobody can set one and no hints appear; indexes that exist stay until an admin removes them. As admin of every team space you can set and remove indexes there yourself.
- **The migration account works at runtime too.** Only the owner of the schema may create an index, so a background task (`collection_indexes`, every 15 seconds) connects with `database.migration_url` when there is an index to build or drop, runs that one fixed statement and closes the connection. Nothing else is done with this account, and between such requests the server holds no connection with it. Keep `database.migration_url` (or `DATABASE_MIGRATION_URL`) set after the start, as compose does. `atrium_migrate` is a database account, not a container: `db-init` still exits after its run.
- **Building takes time on large collections.** An index is built without blocking reading or writing (`CREATE INDEX CONCURRENTLY`), from seconds to a few minutes. A restart in the middle builds it again. If the database refuses (for example for lack of disk space), the index shows the state `failed` with the reason to the admin who asked.
- **What to watch.** The audit log records `collection_index` with the field and `set` or `remove`. `admin_health` lists the background task `collection_indexes` with its last run and error.

### Uploads behind a reverse proxy

The one-time upload links of imports (`POST /import/…` on `instance.base_url`) carry a whole CSV file, up to `max_upload_bytes`. Only this path needs a larger request size at the reverse proxy; everything else can stay at the usual 2 MB. The bundled nginx and `deploy/examples/Caddyfile` already allow 100 MB for `/import/`. For your own proxy, set the same for that path alone, without request buffering if the proxy offers it ([deployment](../deployment.md#requirements-for-every-proxy)). Without it, imports still work through the chat, and an upload larger than the proxy allows is refused with status 413.

### Cleanup

A background task (`collection_cleanup`) runs every hour. It deletes imports that were not committed within `import_ttl`, the states kept for an undo once they are older than `undo_days`, and the counts of slow queries after 30 days. There is nothing to do; until an import is committed, nothing of it reaches the records.

### What to watch

- The audit log records every change to a collection with counts, never values: `collection_create`, `collection_update` (with `admins_only`), `collection_schema` (version, whether it was a widening, how many records changed), `collection_undo`, `collection_index` (field, set or remove), `collection_supplier` and `collection_supplier_detach` (the service account that supplies the records), `collection_source` (where the records come from and how current they are), `collection_archive`, `collection_unarchive`, `collection_delete` (with the number of records), `write_objects` and `import_commit` (records created, changed, deleted, unchanged, refused, values kept in extra), `publish_objects` (the same, when a service brings a whole collection up to date in one step) and `import_upload` (rows and bytes), `relation_add` and `relation_remove` (relation, type, kinds of the ends and only the ID of the end in the space the event is recorded for). Reads of records and relations are not logged. *"What happened to collections this week?"* with `action: collection_*`.
- Collections often hold personal data. What an assistant reads goes to the provider of that assistant; a query sends only the fields it selects and an aggregate only the sums. The descriptions of collections and fields are indexed for the search (and so go to the embedding service), the records are not. Agree with your data protection officer what may go into a collection, especially before switching IBAN fields on.

## Sending between users

Users can send a knowledge entry or a skill to a colleague (`share_knowledge`, `share_skill`). It lands in the recipient's personal space as a draft that only the recipient can read, approve or return; you cannot read it either. Details, rights and protections: [Sending to a colleague](../sharing.md).

- **Off by default.** Switch it on with `sharing.enabled: true` in `config.yaml` (needs `spaces.personal.enabled`) and restart; the two tools are listed only then. The change reaches users when they reconnect.
- **Limits:** `sharing.max_pending_per_recipient` (default 20) caps the received items that wait in one personal space, `sharing.max_pending_per_sender` (default 3) those of one sender in it. Both keep somebody from filling another user's review list. The recipient's quota applies too. They are settings, not runtime quotas.
- **Skills are the point to watch.** A received skill is only a draft in a personal space until its owner releases it. The owner is the reviewer, so brief people to read every file, and expect that risk class C needs you, as everywhere. Block the skill with `block_skill` if one turns out to be harmful.
- **No content in the log.** Every sending is `share_send` with the sender, the recipient (id), the kind and a digest; nothing says what was sent. Ask *"Who sent something to others this week?"* with the filter `action: share_send`.
- **Not covered yet:** the sender is not told the decision, there is no recall and no per-user switch to refuse items (see the [roadmap](../../ROADMAP.md)).

## Notifications

Notifications tell people that something waits for them, or that their rights changed. They are **off by default**; the reasons and the details are in the [design note](../design/notifications.md).

| Event | Who is told by mail |
|---|---|
| `draft_waiting`: an entry or skill waits for review | the curators and admins of the space; you as instance admin only if the space has no admin of its own |
| `draft_approved`, `draft_returned`: a curator decided on a draft | its author |
| `item_received`: somebody sent an entry or skill to a personal space | the owner of that space |
| `review_due`: the review date of an entry has come (once for each date) | its responsible person, or the curators and admins of the space when nobody is named or they have left |
| `health_changed`: a check of `admin_health` changed between ok and failing | the instance admins |
| `task_failed`: a background task failed or was held, or works again; the notice names the task and the reason, no data. Only listed where your edition has such tasks (with Pro the [knowledge pipelines](../pro/knowledge-pipelines.md#day-to-day)) | the instance admins, and the admins of the collection the task keeps up to date |
| `member_changed`: a person was added to a team space, their role in it changed or they were removed | that person only |
| `instance_admin_changed`: the instance admin right was granted or revoked | the person and the other instance admins |

A mail says that something waits ("3 drafts wait for review in the space Operations") and lists what it is: title, type, author, who submitted, approved, returned or sent it, and the note of a return, as an HTML mail in the colours of Atrium with a plain-text part. Each mail carries a badge for the kind of notice, when it happened, a suggested question for the assistant and a line saying why the person is told. It never contains the text of an entry. A mail about a health change shows a status card with every check, its state and a short detail. A web hook (Slack and others) says only that something waits and names no title and no person, because a channel has other readers than the space. Mails go to people who are curator, author or owner by role, but a mailbox is another system: if your organisation does not want titles in mail, keep notifications to the web hook. Nobody is told of their own action, and locked accounts get nothing. Who counts as curator is worked out from the rights at the moment the notice is made (groups, inherited roles and instance admins included).

**Mails about rights look different on purpose.** A change of roles or of the instance admin right is about who may do what, not about content, and it must not be mistaken for a review reminder. The mail opens with a solid band in its own colour (violet for a role in a space, crimson for the admin right) that says *about access, not about content*, shows the role before and after (*Reader -> Admin*), says what the role allows, who changed it and when, and what to do if it was not expected: ask an admin of the space, or, for the admin right, look at the audit log (*"Who are the instance admins, and who changed this?"*). A role is told to the person it belongs to, not to the other members of the space; the instance admin right is also told to the other instance admins, because it is the right to administer everything and nobody should learn by chance that it changed hands. The first members of a new space are told as well. Only a person's own entry counts: an entry of a group, the default role of a space or a role inherited from a space above changes the role of many people at once and is not announced. A web hook says only that a membership or the admin rights changed and names nobody. The mail does not ask people to reconnect their assistant; one that still shows an older tool list reloads the tools of the connector (Claude and ChatGPT both have a function for this) and opens a new chat.

**People can choose.** In the Pro edition every person can switch notices off for themselves (`my_notifications`, see [Atrium Pro](../pro/pro-edition.md#choosing-what-you-are-told)): everything, a kind of notice (the daily report as a whole) or the waiting drafts of one space. The notices about the instance admin right cannot be switched off. `admin_notifications get` says how many people have a choice (`people_with_choices`), never who. A choice reduces what a person is told and nothing else; what they may be told is still decided by their role.

**Drafts and instance admins.** You are admin of every space without having been made one, and with several instance admins everybody would get every draft of every space. So a mail about a waiting draft goes to the curators and admins who have an entry in the space (also through a group or a space above). **Only if the space has no active admin of its own, all instance admins are told**, so that a draft never waits unseen; the mail then reminds you to name an admin for the space. If you are curator or admin of a space by an entry of your own, you are told like any curator. Health and changes of the admin right still go to every instance admin.

**The daily report.** Apart from the events, a mail connection can send a **report** once a day: the figures of the last 24 hours and what waits, for each person by their role. It is chosen on its own: *"Send the daily report through the connection mail at 07:00."* (`admin_notifications set` with `report`, `report_at` in UTC and `report_empty`; your assistant asks you to confirm). It works with no event switched on and changes nothing about the instant notices.

- **Instance admins** get the figures of the instance: knowledge entries and skills (new, changed, archived, deleted), drafts that wait and for how long, decisions, entries whose review date has passed, new accounts, changed roles, new and archived spaces, failing health checks, notices that were given up and spaces that are nearly full. Below them stands a block **System**: how far the indexing is (for example *632 of 732 sections embedded (86 %), 100 new waiting*), when each background task last ran (and an error, if it had one), **how much room Atrium takes and how much is left** (the size of the database with its three largest tables and how it changed over the last days, and the free space of the disk the server runs on; see [Disk space and database size](#disk-space-and-database-size)), and the licence (edition, licensee, end of the term). Only you and the other instance admins get this block.
- **Space admins** get a part for each space they administer, **curators** a part with what concerns the review. Somebody with several roles gets one mail with a part for each space.
- **Only counts:** no title, no text of an entry, no name of a person. Personal spaces are not counted at all. What a person gets is worked out with their rights when the mail is made, so somebody who lost a role gets nothing.
- **A report with nothing in it is not sent.** Nobody gets a mail that says that nothing happened. The block **System** does not change that: it is added when the report is sent for another reason. **Two things always send it:** a licence that ends within 14 days, or that has ended or does not apply any more, and a disk that is running low (see [Disk space and database size](#disk-space-and-database-size)). If you want the mail as a sign that the server is alive, set `report_empty` for the connection.
- **To see it first:** *"Send me the daily report through the connection mail."* (`admin_notifications report`, with confirmation) sends the report of the last 24 hours to your own address at once.
- The time is UTC. Switching the report on, or moving its time, starts with the next occurrence of that time.

**Set up the connections once, in `config.yaml`.** A connection is a web hook or an SMTP server. Its address and password are secrets, so they are set in the file (as `${ENV_VAR}` references) and nowhere else: no tool shows an address, and no tool creates or changes a connection.

```yaml
notifications:
  enabled: true
  connections:
    - name: curators-chat
      type: slack              # the format of a Slack incoming web hook
      url: ${SLACK_WEBHOOK_URL}
    - name: mail
      type: smtp
      host: mail.example.org
      username: ${SMTP_USER}
      password: ${SMTP_PASSWORD}
      from: atrium@example.org
```

- **Slack:** create an app with *Incoming Webhooks*, pick the channel and keep the address like a password: whoever knows it can post to the channel. Other chat systems take the `webhook` type (a signed JSON body, a `secret` of at least 16 characters) through their own automation.
- **Mail:** TLS is required (`starttls` is the default, or `tls`); `tls: none` works only for a server on the same host.
- **Addresses must be HTTPS and public.** A web hook to a private or local address is refused unless you set `notifications.allow_private_networks: true` knowingly.
- **This edition uses one web hook and one SMTP connection** (the first of each kind in the file). Further entries do no harm; `admin_notifications` and `admin_health` say they are not used.
- Restart after a change of the file.

**Then choose what goes where, any time and without a restart.** A connection sends only the events chosen for it: an event that a later version adds (the rights events came with 0.8.1) goes nowhere until you add it. *"Show the notifications."* (`admin_notifications`, action `get`) lists the connections, what goes through each, what was sent and given up, and the events. *"Send the notices about waiting drafts to the connection curators-chat."* sets them (`set` with `events` and `enabled`; your assistant asks you to confirm). Further settings: `mode` `instant` (a notice goes out within about a minute, and notices of one kind are merged, so a bulk import is one message) or `digest` (one mail per person and day at `digest_at`, UTC, default 08:00), and `space_names` for a web hook. *"Send a test notice through the connection mail."* (`test`) sends a mail to your own address or posts to the channel. A connection without a choice sends nothing.

**Data protection.**
- **A mailbox and a chat channel are other systems.** A web hook message names the space only if you set `space_names`, because the readers of a channel may not be members of the space. Mails go to people who are curators or authors of the space, so they name it.
- **A change is audited** as `admin_notifications_set` (with the old and new events) and a test as `admin_notifications_test`.
- **Delivery data is kept for 30 days.** The database holds events (kind, space, ids) and deliveries (counts, state, the last error), never a title or text.

**Watching it.** `admin_health` has a check `notifications`: it says how many connections are on and how many notices wait, and turns `degraded` when notices were given up in the last day or have waited more than 15 minutes with an error. A web hook is retried (30 seconds, 2 minutes, 10 minutes, 1 hour, 6 hours) and then given up; an address that answers 404 or 410 was probably revoked and is given up at once. `admin_notifications` shows the last error per connection, without the address.

**Not covered yet:** reminders that a review date has come (the daily report counts the entries whose review date has passed), titles in a notice, notices about roles that come from groups, direct messages to a person in a chat system, and different connections per space (see the [roadmap](../../ROADMAP.md)).

## Audit log and monitoring

*"Show the last audit entries."* (`admin_audit_log`). Filters: `user` (e-mail), `action` (exact or a prefix with `*`, for example `skill_*`), `space` (with the actions on its collections, which are listed under the name of the collection), `document_id`, `skill` (skill name), `client`, `since`, `until` (RFC 3339 or `YYYY-MM-DD`), `limit` (default 50, at most 200).

### What is recorded

| Area | Actions |
|---|---|
| Knowledge | `store`, `update`, `archive`, `unarchive`, `move`, `delete`, `knowledge_export` (space and number of entries, no content), review decisions (`approve`, `reject`, with `self` when somebody releases their own draft), `search` (hit count; query text only if the user's personal space was not searched), `handoff_save` |
| Skills | `skill_save`, `skill_approve` (risk class, digest, `self_approved`), `skill_reject`, `skill_publish`, `skill_block`, `skill_unblock`, `skill_archive`, `skill_unarchive`, `skill_delete`, `skill_tag`, `skill_move_out`, `skill_move_in`, `share_send` (a sending to a colleague: kind, recipient id and digest, no title or name), reads `skill_get`, `skill_resource`, `skill_list`, `skill_export` (each with `via`: `tool`, `resource`, `rpc` or `export`) |
| Spaces and members | `admin_create_space`, `admin_update_space`, `admin_archive_space`, `admin_restore_space`, `admin_delete_space`, `space_add_member`, `space_remove_member` |
| Users and logins | `login`, `login_denied`, `client_consent` and `client_consent_denied` (client id, the name it gave, the host it sends the user back to), `account_linked`, `admin_offboard_user` (with `admin_right_removed`), `admin_reactivate_user`, `admin_grant_instance_admin`, `admin_revoke_instance_admin`, `revoke_my_sessions`, `admin_revoke_sessions`, `admin_revoke_all_sessions` (number of tokens), `admin_allowlist_add`, `admin_allowlist_remove`, `admin_group_*`, `purge_personal` |
| Refusals | `denied` (tool and reason; role refusals, approval required, rate limits) |
| Collections | `collection_create`, `collection_update`, `collection_schema`, `collection_undo`, `collection_index`, `collection_archive`, `collection_unarchive`, `collection_delete`, `write_objects`, `publish_objects`, `import_upload`, `import_commit`, `collection_export` (each with counts, never values; see [Collections](#what-to-watch)) |
| Relations | `relation_add`, `relation_remove` (type and kinds of the ends, see [Collections](#what-to-watch)) |
| Instance | `admin_context_set`, `admin_context_clear`, `admin_instance_set`, `admin_quota_set` (scope, target, old and new values) |

The server records `audit_purge` when the retention deletes old entries. Each entry has time, user, client label (`claude`, `chatgpt`, `claude-code`, `mcp-skills` for the `skills/*` methods, `api`, `system` for server-side events such as logins), action, space and details.

### A copy outside the database and retention

Two settings in `config.yaml` (`audit:`) let you keep the audit log where the server cannot change it and keep the table from growing for ever: `audit.stdout` writes every event as a JSON line to the standard output for a log collector, and `audit.retention_days` deletes entries older than that many days (at least 30) once a day. Details in [Deployment](../deployment.md#audit-log-outside-the-database).

### Useful questions

- *Everything that happened to one skill:* `skill=code-review`.
- *Who released what, and who approved their own:* `action=skill_publish`, `action=skill_approve`.
- *Who reads which skill and by which route:* `action=skill_get` with `client=chatgpt`; look at `via`.
- *What was moved or deleted:* `action=skill_move*`, `action=delete`, `action=skill_delete`.
- *Failed logins:* `action=login_denied`.
- *Which clients users allowed or denied:* `action=client_consent*`.
- *Changes to members and spaces:* `action=space_add_member`, `action=admin_*`.
- *What happened in a space last week:* `space=Support since=2026-11-01` (searches are not tied to a space).
- *Who changed the schema of a collection or imported into one:* `action=collection_schema`, `action=import_commit`.

### Limits to know

- **Personal spaces** appear only as "personal space" with time and action, never with names, titles or contents.
- **Denied attempts** are logged as `denied` with the tool and the reason (`role does not allow this`, `approval required`, `own version cannot be approved`, `no permission for this tool`, `write rate limit`, `read rate limit`), no arguments, at most once a minute per user, tool and reason. A missing item (`not found`) is not logged, because it may simply not exist. There are **no alerts**; the log is only read by you. Plan a regular review (see [Routines](#routines)).
- The log lives in the same database as the content. Anyone with database administration rights could alter it. Protect the database accordingly. Switch on the copy on the standard output (see [A copy outside the database and retention](#a-copy-outside-the-database-and-retention)) and let a log collector keep it, so that a changed or missing entry in the database shows up against the copy. A hash chain over the entries, which makes a gap or a change detectable on its own, is on the [roadmap](../../ROADMAP.md).
- For request-level detail set `instance.log_level: debug`: the server then logs one line per MCP request (method, tool, resource, client) to its log.

## Operating the system

### Health

*"Show the Atrium health."* (`admin_health`) reports the database, the embedding service, the room Atrium takes and the disks have left (the same figures as the daily report, see [Disk space and database size](#disk-space-and-database-size)), background jobs and tasks, and the edition. The Pro edition adds the check `pipeline_workers`: whether the workers of the [knowledge pipelines](../pro/knowledge-pipelines.md) run, in the same version as the server (`not in use` without pipelines). The TLS certificate is managed by the proxy and not checked by Atrium, so monitor its expiry there. `/healthz` and `/readyz` are for monitoring tools; `/readyz` answers `ok` when the server reaches the database and is not about to stop, else `not ready` with the reason in the log. The embedding service is not part of it, because Atrium answers without it, with full text search; `admin_health` and the notice `health_changed` report it. Behind a load balancer see [Health checks and stopping](../deployment.md#health-checks-and-stopping).

### Disk space and database size

The daily report of an instance admin (block **System**, see [Notifications](#notifications)) answers two questions: how much room does Atrium take, and how much is left?

- **Database size.** What Postgres counts for the database: entries and their sections, the vectors for the search, records of collections, the audit log, the outbox of notices, and all indexes. The report names the three largest tables, so that you see where the room goes (for example *chunks 3.0 GB, audit_log 1.0 GB, documents 256.0 MB*). It reads names and sizes, no content. The embedding model files, the container images, backups and logs are not part of it.
- **How fast it grows.** Once an hour the server notes the size of the database, one value per day (UTC), for 400 days. The report names the change since the day seven days ago, or since the oldest day it has when there is less history: *5.5 GB, +512.0 MB in 7 days*. A database that shrank (entries deleted, space given back) shows a minus. In the first day after an update there is no history yet and nothing is said. This works the same for every kind of database, also for a managed service without a size limit.
- **Disk space (server).** The free space and the size of the disk the **server** runs on (in a container: the disk of the host that keeps the images and, with the shipped compose file, the volume of the database), for example */: 40.0 GB of 160.0 GB free (25 %)*. Free is what a process without special rights can still use, so what other programs on the same disk have taken is already counted. Postgres cannot tell its disk: it knows what the database uses, not what the disk has left.
- **Running low** is when less than `storage.warn_free_percent` of a disk (15 % by default) or less than `storage.warn_free_gb` gigabytes (2 by default) are free. A disk running low is marked in the report and **is a reason to send it**, also when nothing else happened. It also makes the check `disk_space` of `admin_health` fail, so that the instance admins get a notice `health_changed` when the disk runs low and when it is fine again, not only with the next report. With both set to 0 the figures stay information only and the check never fails.
- **A database on another disk or host.** The server can only measure what it sees. If the database files live on another disk of the same machine, mount any directory of that disk into the server container and name its path in `storage.disk_paths` (the paths are listed one after another in the report). Do not mount the database files themselves. For a database on another host or a managed service the disk is not visible, and the line then shows the disk of the server, not that of the database. Some managed services have no size limit to be full at all. What Atrium can say there is the size and how fast it grows; the free space is what your host's or provider's monitoring tells you, and with the growth you can tell how long it lasts.
- **Ask at any time.** `admin_health` has a block `storage` with the same figures (database size, its largest tables, the growth, the disks), measured when you ask, and the check `disk_space`. It needs no notifications. Only the daily report is sent by mail, so for that the report has to be switched on for a mail connection. `admin_support_bundle` also shows the database size.

```yaml
storage:
  disk_paths: []          # empty: the disk the server runs on
  warn_free_percent: 15   # 0 = no warning by share
  warn_free_gb: 2         # 0 = no warning by size
```

### Rebuilding tables and indexes

Postgres reuses the room of rows that were deleted, but it does not give file space back, and an index shrinks only when it is rebuilt. After a big import that is deleted again (or a collection that was replaced) tables and indexes keep their peak size. The database then takes far more than its data justifies, and the figures in the daily report look wrong for what is stored. It does no harm to the data and is only a problem of room. It is not a leak, and in normal use it does not happen: the room is reused.

*"Show the Atrium maintenance plan."* (`admin_maintenance`, action `plan`, read-only) lists the tables and indexes that take much more room than their rows justify, with their size, why they are listed and the room a rebuild may give back at most. An index is listed from 8 MB on when it is five times as large as its table; a table when it takes 8 MB or more for fewer than one live row per 2 KB. The gain is an upper bound: a GIN index may be larger than its table without being bloated, so the figure after a run is what counts. The daily report points at the plan with one line (*Maintenance: 3 tables or indexes take much more room than their rows justify, up to 187.0 MB could be given back*), for information only; it never sends the report on its own and never runs anything.

*"Rebuild the indexes of the maintenance plan."* (`admin_maintenance`, action `run`) rebuilds them. Only names from a fresh plan are taken (at most 50 per run, the biggest gain first in the plan, the smallest object first in the run), and the statements are fixed.

- **Indexes** (`mode=reindex`, the default) are rebuilt one after the other with `REINDEX INDEX CONCURRENTLY`. Reads and writes go on while it runs; each rebuild needs room for a second copy of its index for a while. A rebuild that cannot get its lock within 5 seconds (another long transaction holds it) is skipped and named in the result; run it again later.
- **Tables** (`mode=rewrite`) are rewritten with `VACUUM FULL`. This **locks the table against reads and writes** while it runs, and it needs room for a second copy. It is switched off unless you set `maintenance.allow_rewrite: true`, and meant for a table that took room it does not use any more (for example the staging table of imports) and is quick to rewrite.
- **The confirmation.** A call without `confirm=true` changes nothing and says what would happen: the objects, their size, the expected gain, what is locked and the room the biggest object needs. The assistant has to show this to you and ask. Only then it queues the run.
- **Room check.** Before it queues anything, Atrium checks that the disk has at least the size of the biggest object plus the limit `storage.warn_free_gb` free. It can only look at the disks it sees ([see above](#disk-space-and-database-size)); for a database on another host, check the room there yourself.
- **Rights.** Rebuilding needs the account that owns the schema: with the [separate database accounts](#separate-database-accounts) that is `atrium_migrate` (`database.migration_url`), used for the run and closed again, like for the indexes on fields. A database account that owns nothing (some managed services) is refused with a message before anything is queued.
- **In the background.** A run is queued and a background task (`maintenance`, shown by `admin_health`) takes it within seconds. Only one run can be queued or under way. *"How far is the maintenance?"* (action `status`) shows the state, every object with its size before and after, and what was given back. If the server stops during a run, the run is marked failed at the next start and nothing blocks the next one.
- **Left-over copies.** A rebuild that was interrupted can leave a half-built index named `..._ccnew`. The plan names them, and the next run removes them (only invalid indexes with such a name that nobody is building).
- **Audit.** A run writes `maintenance_run` (mode, the names of the objects, the size before) and, when it ends, `maintenance_done` (result, sizes before and after). Names of tables and indexes belong to the schema, not to any content. Plan and status are reads and are not audited.

By hand, on the host, the same steps are `REINDEX TABLE CONCURRENTLY <table>;` for the indexes of a table and `VACUUM (FULL, ANALYZE) <table>;` for a table, in `psql`; list the sizes of the indexes with `pg_relation_size`.

```yaml
maintenance:
  allow_rewrite: false    # true allows mode=rewrite (VACUUM FULL), which locks the table while it runs
```

### Support information

*"Collect the Atrium support information."* (`admin_support_bundle`) gathers what support needs in one answer: version and build, health, the versions of Go, Postgres and pgvector, the migration, the database size, counts of users, spaces, entries, skills and audit entries, and the settings of `config.yaml`. It contains **no content, no names of people or spaces and no secrets**: settings appear by a fixed list, without passwords, keys, client IDs, addresses of other systems, allowed domains or the organisation's texts. Read it before you pass it on. Each call is audited as `support_bundle`.

### Backups

`scripts/backup.sh` writes a compressed `pg_dump` and removes old dumps; schedule it daily. The dump contains personal spaces, so protect it like the database. Restore into an empty database and test it once. Embeddings are in the dump; changing the embedding model needs a reindex.

### Exporting knowledge

As instance admin you can take everything out, not only a backup. *"Export all Atrium spaces."* (`export_knowledge` without a space) returns a link that works for ten minutes and once. It leads to a ZIP file with one folder per team space, one Markdown file per entry (with type, tags, state, author, owner, review date, origins and version in the header) and an `index.md` for each folder and for the whole export. The archive follows the [Open Knowledge Format](https://github.com/GoogleCloudPlatform/open-knowledge-format) (OKF, version 0.2), so tools that read that format can use it; what only Atrium knows is under the key `atrium` in each header. *"Export the space Support."* does the same for one space.

- **Rights:** the export follows the admin role. Instance admins hold it in every team space, archived ones included. **Personal spaces are never part of the export** and nobody but their owner can export one.
- **What it contains:** entries in every state (approved, draft, returned, archived). The collections of each space that you administer, each in a folder `collections/<name>/` of the space with its records as JSON, `schema.json` and `manifest.json` (see [Collections](#collections)). Not included: older versions of an entry, handoffs, skills (each released skill has its own ZIP export, see [Skills](../skills.md)) and the audit log.
- **The link is a credential.** It is random, valid for ten minutes, works once and is checked again when it is opened: a locked account or a lost admin role gets nothing. Atrium stores only a hash of it, and a restart of the server does not end it. Up to two exports run at the same time; a third is turned away with the request to try again shortly.
- **Behind a proxy:** the link points to `/export/…` on the public address (`instance.base_url`). Like `/mcp`, it needs no login in the browser and must reach the server unchanged.
- **Large instances:** the archive is built while it is sent, so it does not fill the server's memory, but a very large export takes time. Do not close the browser tab; an interrupted download does not open as a ZIP.
- **Trace:** one audit entry `knowledge_export` per space with the number of entries (and of collections and records, if any went along), and one `collection_export` per collection with `via: knowledge_export`.
- **Protect the file.** It holds the knowledge of all team spaces, drafts and archived entries included. Store and share it like a database backup.

For a complete copy that can be restored into Atrium, use the backup above; the export is the readable copy for other uses.

### Updates

- **Releases** are tagged `vX.Y.Z`; use a fixed version in your compose file and update on purpose. **Canary** images (`canary`) follow the development branch: for a test instance only, migrations only go forward, so take a backup first. See [Releases](../release.md).
- Read the **Upgrade notes** in the [changelog](../../CHANGELOG.md) before every update: the server refuses to start with some old settings, and new limits may apply.
- Configuration changes need a restart; the allowlist, context, groups, spaces and members change at runtime.

### Editions and user limit

The **Community** edition is for **8 active accounts** and needs nothing else. It counts registered accounts that are active at the same time, not connected assistants. Locked accounts (after `admin_offboard_user`) do not count, so offboarding frees the seat, and reactivating needs room again. A new account beyond the limit is refused with a message; existing accounts are never affected, so nobody is locked out. The content stays readable and exportable in every case.

For more users and extra features, see [Editions](../licensing.md); with a Pro licence, [Atrium Pro](../pro/pro-edition.md) describes installing and renewing it.

### Separate database accounts

A flaw in the server (or anybody holding its connection string) must not be able to switch off the triggers that freeze released skills, rewrite the audit log or change the schema. The compose setup therefore runs the server with a restricted account and sets the accounts up itself at every start (the service `db-init`, with `APP_DB_PASSWORD` and `MIGRATE_DB_PASSWORD` from `.env`). Without compose (and in a setup that connects as the superuser, where the server logs a warning at start), set the accounts up once with `scripts/db-roles.sql`:

- `atrium_app` (the server): reads and writes the data, can only **append** to the audit log, cannot change the schema, create or drop tables or switch triggers off.
- `atrium_migrate`: owns the schema, runs the migrations at start, builds the [indexes on fields](#indexes-on-fields) that admins ask for and rebuilds tables and indexes when an instance admin asks for it ([maintenance](#rebuilding-tables-and-indexes)).

Then set `database.url` to the first and `database.migration_url` to the second in `config.yaml` (compose does this through the environment). The steps are in [Deployment](../deployment.md#separate-database-accounts). An update that adds tables works without further steps.

### Limits that protect the system

Per user: 120 reads and 20 writes a minute (a tool that changes something counts as a write, except for the actions of the pipeline tools of the Pro edition that only show something). Per address: 20 client registrations, 60 login steps and 300 token requests a minute. These rates are set in `config.yaml`. The storage limits are [quotas](#quotas) and change at runtime. The limits per address rely on `trusted_proxies` being right.

### Embedding and search

Search uses an embedding service you choose (your own TEI server, OpenAI-compatible, Amazon Bedrock). Memory needs, flags for small servers and data protection notes are in [Embedding](../embedding.md).

**Embedding new entries.** The embedding service needs seconds for each section, and an entry of 70 KB has some 40. So that saving never depends on the service, Atrium embeds nothing while saving by default (`policy.inline_index_sections: -1`; a number above 0 embeds that many sections first, 0 = all) but in the background, every 15 seconds, in small batches that also cap the load on the service. The entry is saved and readable at once and found by exact words until then; the duplicate check compares title and text at once and by meaning once the older entry is embedded. `admin_health` (check `embeddings`) says how many sections are still being embedded; the number falls by itself. If it does not, the embedding service is down or too slow: check the check `embedder`. When the service fails repeatedly, Atrium pauses its requests for 30 seconds at a time, so assistants keep getting quick answers: search uses full text and the background embedding waits, and `embedder` says that embedding is paused and why. This is no rebuild and needs no `admin_reembed`. Details in [Embedding](../embedding.md#saving-entries).

**Changing the model.** Vectors of different models are not comparable: after a change of `embedding.model`, sections of the old model are found by full text only, and `admin_health` (check `embeddings`) says how many. *"Rebuild the Atrium search vectors."* (`admin_reembed action=start`, after confirmation) re-embeds them in the background, also across restarts; *"How far is the re-embedding?"* (`action=status`) shows the progress. A model with **another dimension** needs `embedding.allow_dimension_change: true` for one start, which drops all vectors first; remove the setting afterwards. With a paid service, re-embedding costs as much as saving everything did. With your own TEI server, change its `--model-id` and `embedding.model` together: while TEI serves another model than `embedding.model` names, Atrium saves no entries, search falls back to full text, and `admin_health` (check `embedder`) names both models. Details in [Embedding](../embedding.md#dimension-and-changing-the-model).

## Security responsibilities and incidents

**Ongoing.**

- Keep the instance-admin list short and use MFA at the identity provider.
- Review **members and roles** of each space every quarter (ask space admins), and the **allowlist**.
- Restrict allowed domains to what you need; prefer single addresses for guests.
- Check `allowed_redirect_uris` only lists the assistants you use.
- Update regularly (see changelog security notes). Keep the host, proxy and database current.
- Treat the **database and backups** as sensitive: they contain everything, including personal spaces.
- Do not set `dev_mode` outside a developer's machine.
- Run a proxy that offers the hybrid TLS key exchange X25519MLKEM768 and protect the database and backups with disk encryption ([Transport security and post-quantum readiness](../deployment.md#transport-security-and-post-quantum-readiness)).

**Incident playbook.**

| Situation | Steps |
|---|---|
| An account may be compromised | `admin_revoke_sessions` for the user; if confirmed, `admin_offboard_user` to lock it; review `admin_audit_log user=...` for what it did; reset access at the identity provider |
| Tokens may have leaked and the scope is unclear | Remove the source of the leak, then `admin_revoke_all_sessions` (everybody logs in again); the full runbook is in `docs/incident.md` |
| A harmful or wrong skill | Block the version (curator or you), check who loaded it (`skill=..., action=skill_get`), tell the users, have a fixed version reviewed. Delete only if it must disappear |
| Sensitive data in an entry | Archive at once to stop it being served, then delete it for good (that works on archived entries); reads of knowledge entries are not logged, so the audit log shows who changed it and which searches ran, not who read it; tell the data protection officer |
| Credentials leaked in an entry | Treat them as compromised, rotate them first, then delete the entry |
| Unwanted login attempts | `login_denied` entries; tighten the allowlist; check provider settings |
| A curator or author misbehaves | Remove their role (space admin or you); review their recent changes in the audit log |
| An instance admin leaves or should lose the right | A granted right: `admin_instance_admins` with `revoke`, or offboarding. A right from the configuration: edit `auth.bootstrap_admins` and restart |

**Known limits (be honest with your organisation).** Notifications cover the review workflow and the health checks only, with no reminders for review dates; the audit log is not tamper-proof against database administrators; unless you set up the [separate database accounts](#separate-database-accounts) the application connects to the database with a powerful account; and embedding services may process content outside your network if you choose a cloud backend. These points are on the roadmap.

## Routines

**Daily or on demand**
- Check `admin_health` after incidents or updates.
- Answer requests from space admins (spaces, approval, groups, class C skills).

**Weekly**
- Skim `admin_audit_log` for `denied` (who keeps trying things their role does not allow), `login_denied`, `skill_publish`, `skill_approve` with `self_approved`, `skill_block`, `skill_delete`, `delete`, `admin_*`.
- Check that backups ran.

**Monthly**
- List users (`admin_list_users`) and compare with HR: lock leavers ([offboarding](#leavers-offboarding)).
- Read the changelog and plan updates.

**Quarterly**
- Access review: start with `admin_rights_report`, then go through members, roles, groups and the allowlist space by space with the space admins.
- Skill review: which skills exist, which are used (audit reads), which are stale; archive what is unused.
- Test a **restore** of the backup into an empty database.
- Review the context and space descriptions for accuracy.
- Look at the usage of spaces that fill up (`admin_quotas`) and adjust the limits before people hit them.

**New space.** Request from a team lead, check purpose and audience, decide approval and default role, name two curators and an admin, create it, announce it.

**New employee.** Allowlist or domain covers them; they log in once; the space admin adds them.

**Leaver.** HR notice, offboarding procedure, decision on the personal space, group and space clean-up, documentation.

**Update.** Read the upgrade notes, backup, update on a test instance if you have one, then production, check `admin_health` and a test login.

## Troubleshooting

| Problem | What to try |
|---|---|
| Nobody can log in | Check the identity provider settings and the allowlist; `login_denied` in the audit log names the reason. Check `/readyz` and the server log |
| A user cannot be added to a space | They must have logged in once |
| Assistants do not know the new context | Only new connections get it. Start a new chat |
| `/readyz` says `not ready` | The server does not reach the database, or it is stopping. The reason is in the server log |
| The server does not start after an update | Read the log: the upgrade notes list settings that are now refused (for example `dev_mode` on a non-loopback address, a wrong redirect pattern) |
| Search finds nothing new | Indexing is asynchronous; check the embedding service and the health of background tasks |
| Limits trigger for many users at once | Check `trusted_proxies`: if wrong, all users share one address |
| A class C skill is stuck | Only an instance admin can publish it: review and publish, or ask the curators to fix it |
| You cannot read a personal space | By design; ask leavers to move team knowledge out before their last day |
| An upload to an import link fails with 413 | The reverse proxy refuses the size. Allow `max_upload_bytes` for `/import/` ([Uploads behind a reverse proxy](#uploads-behind-a-reverse-proxy)), or import through the chat |
| A space admin cannot mark an IBAN field | `collections.allow_iban_fields` is off. Switch it on only after a decision of your organisation, and restart |
| A team space cannot be deleted although it has no entries | It still holds a collection (archived ones included). Delete the collection first, or archive the space |

## FAQ

**Can I read an employee's personal space?** No. Not even for investigations. For leavers, ask them to move team knowledge out before the last day.

**Can I see who searched for what?** Searches are logged, but with the query text only when the search did not include the user's personal space (for example when the assistant restricted it to team spaces); otherwise only the number of hits is kept. Search events are not tied to a space, and reads of single entries are not logged.

**Is Atrium safe against quantum computers?** Atrium holds no private keys or signed tokens of its own: its tokens are random values stored as SHA-256 hashes, and its link signatures are HMAC-SHA256, which quantum computers do not weaken in a practical way. What is exposed is the public-key cryptography of the connections (TLS key exchange and certificates, and the signatures of your login provider), which belongs to your proxy, your tunnel and your provider. Make sure the proxy offers the hybrid key exchange X25519MLKEM768; the bundled nginx does. Details and a check command: [Transport security and post-quantum readiness](../deployment.md#transport-security-and-post-quantum-readiness).

**How do I see who may do what?** Ask for the rights report (`admin_rights_report`): every team space with its default role and all members and groups, plus the instance admins.

**How do I make someone an instance admin?** Ask your assistant: *"Make maria@example.com an instance admin."* (`admin_instance_admins`, `grant`). The person must have logged in once and gets the tools at the next connection of their assistant. Addresses in `auth.bootstrap_admins` stay instance admins whatever is done through the tool.

**Can management read everything without running the system, or IT run it without reading everything?** Not with the instance admin right alone: it makes a person admin in all team spaces and gives all admin tools; only personal spaces stay closed to everybody. The Pro edition can take the automatic content access away from instance admins, so that they manage all spaces but read only those they are members of ([Atrium Pro](../pro/pro-edition.md#separating-content-from-operations)).

**Can I give somebody access to one sub-space without the spaces above?** Yes, with the Pro feature `space_hierarchy`: enter them in that space only. Memberships flow down the tree and never up. See [Atrium Pro](../pro/pro-edition.md#spaces-below-other-spaces).

**What happens to a tree when the Pro licence ends?** It keeps working and nobody loses access. Only changes that narrow rights stay possible (taking a space out, switching the inheritance off) until a licence with the feature is installed again.

**How do I connect a script or a CI job to Atrium?** With a service account and a token, in the Pro edition: [Connecting other systems](../pro/service-accounts.md). A token is created on the server, never through an assistant.

**Can I turn approval on for an existing space?** Yes (`admin_update_space`). Existing entries keep their status.

**What happens to a space I archive?** It disappears for everybody except instance admins; content is kept and can be restored. An empty space can also be deleted for good (`admin_delete_space`); one with content or with spaces below it cannot.

**Can I change someone's role in a space?** Yes, as admin of every team space (`space_add_member`). Prefer asking the space admin.

**How long are logins valid?** Access token one hour, refresh token 30 days, absolute 90 days.

**Where do I find the technical documents?** In the `docs/` folder of the repository, linked from this guide.

**Do users need to be told about the audit log?** Yes. Say what is recorded (actions, not contents of personal spaces) and who can read it.

**Can I export the audit log?** Not as a file yet. Query it with filters (at most 200 entries per call, narrow by time or action).

**Is there a notification when drafts wait for review?** Yes, if you switch it on: see [Notifications](#notifications). Even then, agree turnaround times with curators; a mail can go unread.

**I have more users than Community allows. Are they locked out?** No. Every active account keeps working; only new accounts and reactivations are refused until there is room.

**What do I send when I ask for support?** The answer of *"Collect the Atrium support information."* (`admin_support_bundle`), the time of the problem and what you asked. It holds no content, names or secrets; read it before you send it.

**Can I switch to another embedding model later?** Yes. Change the model in `config.yaml` (with your own TEI server also its `--model-id`), restart, and start *"Rebuild the Atrium search vectors."* (`admin_reembed`); search keeps working by full text until the rebuild is done. A model with another dimension also needs `embedding.allow_dimension_change: true` for that one start. See [Embedding](../embedding.md#dimension-and-changing-the-model).

**Can I rename the instance later?** Yes, the short name and the organisation with `admin_instance`, without a restart; the product name stays in the configuration. Changing `short_name` or `organization_name` in `config.yaml` after the first start has no effect.

**Can I see the collections in personal spaces?** No. They belong to their owners alone, like everything in a personal space; no tool shows them, and the audit log keeps only the action and the time.

**How do I give a team more room for records?** *"Allow the Sales space 2,000,000 records in its collections."* (`admin_quotas`, `objects`; `collections` and `object_bytes` work the same way). No restart is needed.

**Do I have to change the reverse proxy for collections?** Only for the one-time upload links of imports, which carry a whole file to `/import/`. The bundled nginx and the example Caddyfile already allow it; for your own proxy see [Uploads behind a reverse proxy](#uploads-behind-a-reverse-proxy).

**How much room does Atrium take, and when will the disk be full?** The daily report says what the database takes and what is left on the disk (see [Disk space and database size](#disk-space-and-database-size)). It shows today's size and its change over the last days, not a forecast: set that growth against the free space of the disk and you know how long it lasts. A disk running low sends the report on its own.

**The database is much larger than my data. Why?** After a big import that was deleted again, Postgres keeps the room it took (see [Rebuilding tables and indexes](#rebuilding-tables-and-indexes)). Ask the assistant for the maintenance plan: it lists what could be given back, and a rebuild of indexes runs without blocking anybody.

**Are collections in the backup and the export?** In the database backup, yes. In `export_knowledge`, yes, as JSON with schema and manifest, for the collections the exporting admin manages. One collection on its own, also as CSV, is exported with `export_objects` (*"Export the collection partners as CSV."*), by the admins of the collection.

**Does the update with relations need anything from me?** No. Migration 26 adds one table and three triggers, applied like every migration when the new version starts; nothing is configured, and the restricted database account gets its rights through the default privileges like for every new table.
