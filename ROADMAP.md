# Roadmap

What is planned next and what is deliberately left open. The order within a section is not a commitment; commitments only exist as entries in the [CHANGELOG](CHANGELOG.md).

Ground rules: Atrium is offered commercially to companies of different sizes. Security comes before convenience, risky features are off by default, and one instance serves exactly one organisation. The AI assistant is the main interface: not every feature needs a web UI, but every important feature needs a clear, safe and consistent tool interface. Atrium is the durable, vendor-neutral memory of the organisation, not another wiki.

The guiding question for all knowledge features: does an assistant find the right, current entries the user may see, classify them correctly and cite them traceably, whichever AI system the user works with?

## Next

### Reliable knowledge (built in 0.10.0; what is left)

Summarising with `replaces` (see [docs/relations.md](docs/relations.md#summarising-entries)) and the review reminders with the notifications they depend on are built.

- **Review reminders:** knowledge types, responsible people and review dates are built ([design](docs/design/knowledge-metadata.md)); overdue reviews show in entries, `list_knowledge review=due` and `whats_new`. Responsible people and curators are told when a review date has come (event `review_due`, see [notifications](#notifications)). Still open: a notice shortly before the date, and recording the last review as its own date.

### Notifications

A first step is built, off by default: a few events (draft waiting, approved, returned, item received, health changed, a changed role in a space, a granted or revoked instance admin right), delivered by web hook (Slack and a signed generic form) and by e-mail to the people their role names, instantly or as a daily digest, and a daily report by mail with the figures of the last 24 hours and what waits, for instance admins, space admins and curators, independent of the events and not sent when it is empty ([design](docs/design/notifications.md), [guide](docs/user/05-instance-admin.md#notifications)).

- **Still open:** further refinements (a review date is announced once it has come; a notice before it, as a lead time, is open). Notifications must not carry metadata to people who may not see the entry.
- **Personal choices:** every person chooses which notices they get (by kind of notice and by space) or none at all, for example an instance admin who is only the stand-in and does not want the daily mails. Today what a person gets depends only on their role. The notifications now read such choices (a table, nothing changes without rows) and the Pro edition offers the tool to make them; a plain switch "no notices for me" in Community is deliberately not offered for now. Still open: a choice of one's own time for a digest, and a hint for the instance admins when every curator of a space has switched its drafts off. Until then the mails are kept few by the rules above: an instance admin is told of a waiting draft only when the space has no admin of its own, and the daily report holds only what there is to say.
- **Daily report, remainder:** the block "System" for instance admins (indexing, background tasks, database size and free disk space, licence) is built; open are a threshold for background tasks that did not run for too long, a forecast of when the disk would be full (the growth of the database is in the report; the free space of a remote or managed database is not visible to Atrium), a separate figure for drafts that were submitted again, a threshold for how long a review may be overdue before it is called out, other times per role or per person, and a report in a chat channel. The report counts the entries whose review date has passed; a notice to the person responsible when a date has come is still open.
- **Rights, remainder:** only a person's own entry in a space is announced. Roles that come from a group, the default role of a space or a space above change many people at once and are not worked out one by one; a notice for the members of a group is a possible next step. Whether the space admins should be told too, and a setting per space, belong with the rules per space that are not part of this edition.
- **Further channels:** Teams and Mattermost already work through the `webhook` form and their own automation. A Telegram bot would need its own connection type (the token is part of the address) and, for personal messages, a start link and an endpoint for the answers of Telegram; build it when a customer asks.

### Sending to a colleague, follow-ups

Sending an entry or a skill to a colleague's personal space is built ([docs/sharing.md](docs/sharing.md)). Still open: the sender seeing the outcome and recalling an item that is still waiting (needs a small table of sent items, which the first version avoids on purpose), a switch for a single user to refuse items, and sending to a group of people or a team space (which would be an ordinary draft in that space, not a personal one).

### Security, remainder of the audit of 2026-11-03

- audit log: an optional hash chain over the entries, so that a gap or a change is detectable. The copy on stdout, the retention period and the append-only server account exist.
- abuse detection (unusually many reads, failed token checks) in `admin_health`

### Editions and release

Community (this repository, up to 8 active accounts) and Pro are built from one code base ([docs/licensing.md](docs/licensing.md)).

### Tool list after a change of rights or an update (known behaviour, handled by hand)

Clients read the tool list once per connection and do not reliably refresh it. After an update of the server a client that cached the list does not see new tools (seen with ChatGPT after 0.9.0, when `list_relations` and `manage_relations` were missing until the connector was reloaded), and a user who becomes curator or space admin may keep seeing the compact form of the curator and space admin tools. The way round is settled and documented in the user guides: update (reload) the tools of the connector in the assistant's settings, and start a new chat or session if it still shows the old list. A reconnect is not needed. Only the listed tools and their descriptions are stale: rights are checked on every call, so nothing is ever allowed that should not be.

Atrium marks its answers as not cacheable (`ttlMs: 0`, scope `private`) and sends no `notifications/tools/list_changed`. In a measurement with Claude Code 2.1.321 no refresh followed a change of rights within five minutes; one reload came after exactly six minutes, for a reason not yet established. Possible improvement, only if customers find the manual step a burden: send list-changed notifications over `subscriptions/listen` (needs a long-lived server and a registry of open streams per user instead of one server per request), after finding out which clients act on them.

### Collections, next steps

Collections of structured records are built ([docs/collections.md](docs/collections.md)): typed fields, keys, exact queries and aggregates, imports through the chat or a one-time upload link, exports as CSV, JSON or ZIP through a one-time download link and together with the knowledge of a space, schema changes with a dry run and an undo of the last migration, and relations between records, collections and entries ([docs/relations.md](docs/relations.md)). Still open:

- **Measure:** a load test with 100,000 and 1,000,000 synthetic records (filters of different selectivity, sorting, aggregates, imports, exports, parallel writers) on the reference hardware. Today `eq`, `in` and `contains` on lists use a GIN index on the data, and ranges and sorting use an index on the field where an admin set one (with hints when one would pay off); `ne`, `contains` on texts, aggregates and fields without an index go through the records of the collection, and later pages of a sorted result cost more than the first (the cursor is an offset). Counts (missing values, `describe_collection`, limits) no longer read the records. Further steps to weigh with the measurement: the GIN index holds the records of all collections together, a page cursor that continues from the last sort value instead of an offset, indexes over two fields (a filter and a sort), and whether the defaults of the hints (1 s, 10,000 records, 5 queries, a range counts when it picks out at most one in ten records) fit.

  A first, informal run exists (4 December 2026, a canary on a small shared test host, Postgres limited to 512 MB, the embedding service and document writes running at the same time): about 500,000 synthetic records of six fields in one collection. An import of 50,000 records (9 MB, through a one-time upload link) took about 15 seconds for the check and the commit together; the larger imports went through in packages of 100,000. Aggregates that group over three fields and touch every record took about 7 seconds, with and without an index on the filter field (the filter picked out all records, so no index could help), and three such queries at once ran into the limit of 15 seconds. It was one measurement on a busy host, not a baseline: the figures say that the paths work at this size, not how fast they are on the reference hardware. It led to two fixes in the hints: a range counts only when it picks out few records, and a query that is stopped at the limit counts too. A second run on 19 December 2026, on the same test instance (its health checks were all fine, but the load on the host was not measured), went to 49,000 records (the limit of a personal space) in two stages of 10,000 and 39,000, imported through the upload link in 2.5 and 3.5 seconds, each with the check and the commit behind it. Aggregates over all records, a range filter with sorting and a count, `contains` on a text, a lookup by key and an aggregate over three fields were run at both sizes; none was slow enough to raise a hint (over one second) and none ran into the limit. Per-query times were not recorded, so the run shows only that nothing crossed the thresholds, not by how much. The load test above still has to be run on a quiet instance, with the stages and the figures named there and with timings taken on the server.
- **Review for spaces with mandatory approval:** records have no drafts, so only admins write there. A change set that a curator approves as a whole would let authors write too.
- **History per record** (today: a revision counter, the audit log with counts, and the undo of the last migration), with a retention that fits data protection.
- **Very large exports:** `export_objects` exports one collection, and `export_knowledge` takes the collections of a space along (as JSON with schema and manifest). Still open is a background job with progress for very large exports, if the load test shows that downloads take too long.
- **Relations, next steps:** queries along several relations and joins between collections only for concrete use cases.
- **Merging duplicates**, and a way to clear a value through an import (empty cells leave a field as it is).
- **Machine feeds** from a CRM or ERP with stable external keys, through the service accounts of the Pro edition, like the sync of Git files.

### Documentation and operations

- **Bloat after large imports, what is left:** `admin_maintenance` (plan, run, status; [docs/design/maintenance.md](docs/design/maintenance.md)) rebuilds tables and indexes that keep their peak size after a big import was deleted again. The limits of the plan (an index from 8 MB that is five times its table, a table from 8 MB with fewer than one live row per 2 KB) fit one observed case and are to be checked against a second instance with real data, in particular against the GIN index of a large collection. A first data point from a test instance (19 December 2026): after a collection of 49,000 records was imported and deleted again, the plan named the GIN index of the records (11.9 MB for a table of 304 kB, 106 live rows) once the automatic clean-up had run, not right after the delete; the rebuild with `mode=reindex` took it down to 48 kB and the database from 58.0 MB to 46.1 MB, without blocking anybody. Still open: a collection of several hundred thousand records, where the GIN index is large enough for the rebuild to take noticeable time and room. A rebuild by itself after a large import is not planned: it needs extra room and locks.

- The user guides in `docs/user/` exist (Markdown and PDF). Still to do after the rollout: adapt the manual in the space "Allgemein" to them and to the archive behaviour, and set the description of "Allgemein" and the instance context.
- Make the language of server messages configurable, if customers ask for it. English is the default and only language for now. Comments in the code that refer to a "concept" document by section number should be replaced by a self-contained explanation.

## Skill registry (strategic)

Atrium becomes the controlled registry and distribution service for company-wide skills (the open [Agent Skills](https://agentskills.io) format: a `SKILL.md` with metadata, instructions and optional references, assets and scripts). Spaces, roles, review, versioning and audit are reused. The idea comes from a ChatGPT test against a demo server; the assessment below is ours.

**Why it fits, and the one rule that matters.** A skill is deliberately an instruction to an assistant. Knowledge entries are untrusted data and must never steer an assistant (the reason for the untrusted-content notices). The two must therefore never share a trust path:

- Skills are a separate kind with their own tools. `get_knowledge` stays pure data retrieval, and an ordinary entry can never become a skill by what it says.
- Atrium decides which concrete skill version, after which checks, may be offered to which users. The client decides whether to activate it and which tools, files and network access it allows. A declared `allowed-tools` is a request, not a permission. Atrium cannot enforce what a foreign client does and must not pretend to.
- Publishing a knowledge entry does not grant the right to distribute skills. The admin right for entries is not carried over to skills without a separate decision, and self-approval of skills is restricted.

**Data model from day one** (so that distribution can change later without migrating): a skill is a versioned package with its own identity, owner, space and status, not a Markdown field.

- Releases are immutable and addressed by version and manifest digest (sizes and SHA-256 per resource). A change is a new version with a new review. A hash proves the file matches the approved manifest, not that it is harmless.
- Resources have safe relative paths (no traversal, no symlinks). Scripts and assets are allowed in the model but forbidden in the first version.
- "Approved" and "published" are separate states, and a release can be blocked. Review, publication and activation are decoupled.
- One transport-neutral service ("skill X, version Y, resource Z") checks space rights, status and integrity on every list, manifest, file and old-version read. Export, sync and MCP endpoints all use it.
- Audit covers create, change, review, approve, publish, read, block and export. Actual execution can only be observed if clients report it.

**Review.** The existing draft and curator review is reused and extended: technical check of the whole package (format, references, paths, requested capabilities), subject approval by a curator, and for riskier skills a security approval by a separately authorised role. Risk classes are Atrium's own proposal, not part of the standard: A instructions only, B tool use, C critical actions (deploy, delete, send data out). The class must not rely on what a `SKILL.md` says about itself.

**Phases**

1. **Text skills over plain MCP tools (implemented, see [docs/skills.md](docs/skills.md)).** The skill model above, with the tools `store_skill`, `list_skills`, `get_skill`, `get_skill_resource`, `review_skill`, `publish_skill`, `block_skill`, `unblock_skill`, `archive_skill`, `unarchive_skill` and `delete_skill`. They work in every MCP client, so a skill stays usable where a client does not know the skills extension (graceful degradation). Published skills are announced to the assistant in the per-user instructions. `SKILL.md` and referenced text files only, and Atrium never runs anything. Includes the negative tests: skill prompt injection, unauthorised listing and reading, tampered packages, old and blocked versions, traversal, malformed manifests, privilege escalation.
2. **Standard distribution over MCP (extension and export implemented, see [docs/skills.md](docs/skills.md)).** The MCP Skills extension (SEP-2640: `skills/list`, `skills/get`, files as `skill://` resources) on top of the same internal service, and a ZIP export of a released version (`GET /skills/export/...`). Atrium is in daily use with ChatGPT, Codex, Claude Code and Claude chat at a first customer. Still open: a written list of what was checked per client and version, the skills extension included, before claiming compatibility (the extension does not depend on it, the tools remain the fallback), and a local sync adapter for clients that prefer installed skills. The adapter needs a way for a command line tool to obtain a token, and the update and revocation rules from phase 3.
3. **Richer packages.** Scripts and assets, dependencies, risk-based security review, policy-controlled updates and revocation, optional usage tracking with data protection in mind.

**Installation versus loading at runtime.** Phase 1 loads at runtime through the tools, which gives the strongest control: every fetch passes the server, so pinning, revocation and audit hold without local copies. Installation (export, sync) comes in phase 2 and keeps the same rules: a client pins a concrete version and never switches silently (the default of the tools is only a lookup aid); a running task keeps its version; revocation cannot recall local copies without client cooperation, so document expiry and rollout rules.

**Limits of the tool path, to be said openly.** The assistant has to be told that skills exist (done through the instructions, capped to a few entries). Models usually treat tool results as data, so the tool descriptions state that a skill is followed only when the user asks for it, and results carry origin, version and digest but no rights. How reliably a given client follows such a skill must be tested per client. Scripts cannot run in a plain chat client, which is why phase 1 is text only.

**Done when** a published version can be exported and later read remotely with identical resources and hashes, a published release never changes, an unauthorised client sees neither lists nor files, a blocked version is refused on new fetches, and no tool call gains rights from skill content alone.

## Later

- **Hierarchical spaces, remainder:** team spaces can sit below each other with inherited rights, the nearest entry winning (a Pro feature, see [Atrium Pro](docs/pro/pro-edition.md#spaces-below-other-spaces)); the rights model, the tool `admin_space_parent` and the rights report are built. Still open:
  - **A preview before a change:** before a space is put below another one, or the inheritance is switched on, show who would gain access; and what a lapsed licence would take away, so that an admin can see it before it happens.
  - **Position in the lists:** `list_spaces` and the instructions of the assistant do not show where a space sits in the tree.
  - **Searching including sub-spaces** as a separate step: knowledge and skills stay in their space.
- **Roles for customers with high protection needs:** instance admins are admin in every team space by default. The Pro edition can separate operations from content (instance admins then read only the spaces they are members of, see [Atrium Pro](docs/pro/pro-edition.md#separating-content-from-operations)). Still open: a waiting period with a second admin when transferring personal spaces, a separate right for reading the audit log, and notifications. Personal spaces are already closed to everyone except their owner.
- **A draft next to the released version:** authors of spaces that require approval cannot change approved entries today.
- **Correction reports:** readers flag an entry as wrong, incomplete, unclear or outdated, with a reason and the place concerned. The owners get a reviewable item; reports never overwrite binding knowledge directly.
- **Citations:** stable, resolvable references that name the version used and the section (the heading path is already stored per chunk and returned by search, the document version is not yet part of a hit), also for older versions and direct links, with the same rights checks. An answer should say "policy X, version 4, section 3.2".
- **Duplicate hints after background embedding:** since new entries are embedded asynchronously, the check for entries of similar meaning cannot run while saving (title and text are still compared). The `index_pending` task should compare an entry as soon as it has its vectors and show curators the likely duplicates.
- **Contradiction hints:** find semantically related entries and show a curator likely conflicts (for example two different hotel limits) with the entries and sections concerned. The assistant does the comparing on request, in the same way as summarising; the server stays free of a model of its own. Nothing is changed automatically, because context such as date or location may explain a difference. Duplicate detection at save time exists already.
- **Import:** Markdown entries with titles, tags and provenance, for migration from wikis. Mind rights, duplicates and stable links. Structured data (CSV) goes into collections, whose import is built ([docs/collections.md](docs/collections.md#imports)). Export is built: admins export spaces and the whole instance, everybody their personal space, as Markdown files (`export_knowledge`). Not part of it yet: older versions of an entry, skills in bulk and the audit log.
- **Connecting other systems, remainder:** service accounts, tokens (created on the server only) and the sync of a Git repository's Markdown files are built (a Pro feature, see [Connecting other systems](docs/pro/service-accounts.md)). Still open, on the same access:
  - **More ways in and out:** a small REST interface for tools that do not speak MCP, notifications about changes (webhooks), and OAuth client credentials as a second kind of token. Today a token is accepted on `/mcp` only.
  - **More sources:** connectors for wikis and ticket systems, which hold credentials for those systems and so run as their own processes next to Atrium, not inside it.
  - **Looking after the accounts:** a notice in `admin_health` and the rights report for a service account whose responsible person has left or whose token ends soon (today only the list of `admin_service_accounts` says so), and a hint in the offboarding of the person who answers for one.
  - **Draft next to the released version** (see below) would let a sync into a space with approval replace an approved entry without curator rights on the account.
- **Search quality:** a test corpus of questions with expected references, run regularly against ranking, recall, synonyms, chunk boundaries, embeddings, rights filters and stale hits. It shares its tooling with the load test below. With it, compare smaller or newer embedding models with bge-m3 on German content (candidates: Qwen3-Embedding-0.6B, Apache 2.0; EmbeddingGemma-300m, Gemma terms and a gated download) for hits, speed on 2 cores and memory; `admin_reembed` makes a switch possible.
- **More relation types between entries:** relations are built with a fixed catalogue ([docs/relations.md](docs/relations.md)). Still open: types such as "supplements", "requires", "conflicts with", and assistants that suggest relations for people to confirm. The replaced entries of a summary are shown by `list_relations` only so far, not yet in `get_knowledge`.
- **Skills and knowledge side by side:** both content types should offer the same functions wherever the difference in trust allows it. Skills now have archive, restore, delete, unblock, tags, filters (`tag`, `query`, `status`) and quotas. Moving a skill (`move_skill`, reviewed again in the target space) and the audit filters by skill and client are done. Still missing: searching skills by meaning (embeddings), reading an archived skill before restoring it, a duplicate warning, and the strict space rule for `replaces` between skills. Open question: whether a space admin may delete skills that never left draft, rejected or approved (nothing was ever served).
- **Server support for the shipped knowledge skills** (`skills/knowledge-ingest`, `skills/knowledge-lint`): a tool that lists the lint candidates of a space (review due, very similar pairs of entries, drafts waiting for long, entries without tags), one that finds the related entries for a long source section by section, and `list_knowledge` paging or sorting by age, so that a lint reaches the oldest entries of a space with more than 100. Deterministic and rights-checked; the reading and writing stays with the user's assistant.
- **Knowledge gaps:** aggregate frequent searches without a hit into proposals for missing entries. This conflicts with the current decision not to log search texts, so it needs an explicit opt-in, aggregation and no link to a person; it never publishes invented answers.
- **Usage statistics:** aggregated frequent questions, unused entries, searches without hits, open approvals and due reviews, strictly without watching individual employees.
- **Groups from the identity provider:** map groups to spaces, with protection against stale groups (never more than reader through groups, reconciliation at every login, visibility for admins).
- **Client ID Metadata Documents:** the client registration the OAuth specification prefers. Dynamic Client Registration works with Claude and ChatGPT today.
- **Reranker** for better search results (the configuration section exists, the code does not).
- **Privacy:** tool to anonymise users in the audit log.
- Test **Entra login** against a real tenant and **Bedrock** against a real AWS account.

## Scaling (not measured yet)

Statements about data volume and performance are estimates so far. Before making firm promises to customers:

1. Load and multi-user test with synthetic corpora (100k, 1M, 10M chunks) and permission filters of varying selectivity, above all for filtered vector search, with parallel search, read, write, approve, archive, rights changes and sessions. Measure latency, errors, index consistency, background jobs and race conditions.
2. Remove the bottlenecks of running several instances: role cache and rate limits per process (replace with `LISTEN/NOTIFY` and a shared counter), periodic jobs on one instance only (leader lock), separate pools for reads and writes, asynchronous audit, a cache for query vectors.
3. Operations guide for read replicas, load balancer and Postgres cluster.
4. Regular compatibility runs against ChatGPT, Codex, Claude Code, Claude chat and later clients: tool discovery, OAuth, timeouts, aborts, retries, error codes, and relevant changes of the MCP specification. The clients named are in daily use at a first customer; what is missing is a written, repeatable list per client and version, kept with each release.

## Already covered or deliberately not planned

- **Assistant proposes entries from a conversation:** already how Atrium works. The assistant stores only on the explicit request of the user, `draft=true` sends it to a curator, and similar entries are checked before saving. No further feature planned.
- **Several customers on one instance.** An instance belongs to one organisation; separate customers get separate instances.
- **Heuristic detection of prompt injection** in the store. It would give false security. Instead, content is marked as data and risky actions need the user's confirmation. For skills, the answer is the separate trust path above, not a filter.
