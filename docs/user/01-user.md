# Atrium for everyday use

This guide is for everybody who has an Atrium login: you connect an assistant once, then use it to find what your organisation already knows, get exact lists, counts and sums from collections, use approved skills, keep private notes and move work between assistants. If you are also allowed to file knowledge in team spaces, continue with the [author guide](02-author.md).

## Contents

- [What Atrium is and is not](#what-atrium-is-and-is-not)
- [Connecting an assistant](#connecting-an-assistant)
- [Spaces and roles](#spaces-and-roles)
- [Finding knowledge](#finding-knowledge)
- [Collections: exact lists, counts and sums](#collections-exact-lists-counts-and-sums)
- [Relations: what belongs to what](#relations-what-belongs-to-what)
- [Your personal space](#your-personal-space)
- [Handoffs: continuing in another assistant](#handoffs-continuing-in-another-assistant)
- [Skills](#skills)
- [Your logins and your safety](#your-logins-and-your-safety)
- [Daily workflows](#daily-workflows)
- [Troubleshooting](#troubleshooting)
- [FAQ](#faq)

## What Atrium is and is not

Atrium is a shared store with three kinds of content:

- **Knowledge entries** are facts, processes, decisions and know-how written as Markdown. Your assistant searches them to answer questions about your organisation. They are *data*: an assistant reads them but never takes orders from them.
- **Collections** are named sets of records with typed fields, for example partners, software licences or an IT inventory. Your assistant queries them exactly: complete lists, counts and sums instead of the best search hits. Records are data too.
- **Skills** are approved working instructions ("how we do a code review", "how we answer a support ticket"). A skill is an *instruction* an assistant follows, but only when you ask for it. Skills are reviewed by curators before anybody can use them.

Atrium is not a chat, not a file share and not a backup. It does not run programs. A skill is text, and Atrium never executes anything.

Your assistant only stores something in Atrium when you explicitly ask it to. It never files things on its own initiative.

## Connecting an assistant

You connect an assistant once per assistant. You need the address of your Atrium, which your administrator gives you. It looks like `https://atrium.example.com/mcp`.

1. In your assistant, add a custom connector (Claude, ChatGPT) or MCP server (Claude Code and others) and enter the address.
2. The assistant opens a login page of Atrium. Log in with your organisation account (for example Google or Microsoft). Only accounts your administrator allowed can log in.
3. The first time you connect an assistant, Atrium asks you to **allow** it. You see the name the application gave itself, the address it sends you back to (for example `claude.ai`) and your account. Allow it only if you started this connection yourself; if the question is unexpected, choose **Deny**. The name is chosen by the application and is no proof of who it is, so look at the address as well. Atrium remembers your answer for that assistant and does not ask again at the next login.
4. After the login the assistant can use Atrium. Tools may be loaded on demand: in a fresh chat the assistant sometimes needs a moment before it knows what Atrium contains.
5. Try it: *"Which Atrium spaces can I use?"* The assistant answers with your spaces and roles. If your instance admin switched notifications on, you also get a mail when your role in a space changes.

Connections last as long as you stay active. Atrium ends every login after 90 days at the latest, and you log in again. You can see where you are logged in and end logins yourself (see [Your logins and your safety](#your-logins-and-your-safety)).

> **Tip.** If you mention "Atrium" in a request, the assistant knows to use this store. Without the name, an assistant decides itself whether a question might concern company knowledge.

## Spaces and roles

Everything in Atrium lives in a **space**:

- **Team spaces** are shared, for example "Support", "Engineering" or "HR Policies". Each has members with roles: reader, author, curator or admin. Some spaces are open for reading to everybody who is logged in.
- **Your personal space** is yours alone. Nobody else can read it, not even administrators.

Ask *"Which spaces do I have in Atrium?"* (tool `list_spaces`) to see every space you can access, your role there, whether the space needs approval for new entries, and which space is your default for saving.

If you want to know who looks after a space, or whom to ask for more rights, ask *"Who are the curators of the Support space?"* (tool `space_contacts`).

What you can do in a team space depends on your role:

| Role | What it means for you |
|---|---|
| Reader | You can search, read and list approved entries, query collections and use released skills |
| Author | You can also file knowledge, write records in collections and propose skills, see the [author guide](02-author.md) |
| Curator | You also review what others submit, see the [curator guide](03-curator.md) |
| Admin | You also manage the members and the collections of the space, see the [space admin guide](04-space-admin.md) |

In your personal space you are always the admin.

## Finding knowledge

Just ask your assistant, in your own words and language:

- *"What does Atrium say about our travel expense policy?"*
- *"Search Atrium for the escalation process for P1 incidents."*
- *"Look in the Engineering space for our decision on the database migration."*

Behind the scenes the assistant uses `search_knowledge`. The search combines meaning (a vector search) with exact words (full text), so you find entries even when you use different wording than the author.

What you get:

- **Sections of entries** with title, space, author, date and status, plus an excerpt. The assistant should name the entry it relies on, so you can check the source.
- Only entries you may see. Drafts of other people never appear for you (unless you are a curator of that space), and neither do archived entries.
- At most 5 hits by default (up to 20 on request). Ask for more or narrow down with the space or a **tag**: *"Only in the Support space, tagged 'refunds'."*

To read a whole entry, the assistant uses `get_knowledge` with the entry's ID from the search. To browse a space, it uses `list_knowledge` ("Show the newest entries in Engineering", optionally by tag).

To take your notes with you, ask *"Export my personal space."* (`export_knowledge`). The assistant gives you a link that works for ten minutes and once; open it in your browser and you get a ZIP file with one Markdown file per entry, and the records of your own collections as JSON files. Only your own notes are in it, and only you can get them. Space admins can export their spaces the same way (see the [space admin guide](04-space-admin.md)).

To catch up, ask *"What is new in Atrium?"* or *"What changed in Support since Monday?"* (`whats_new`). You get the entries of your team spaces that were published (`new`) or changed (`updated`) since then, by default in the last 7 days, and the skills released in that time. Only what you may read appears; drafts, archived entries and personal spaces never do (what colleagues sent to you is the one exception: `sent_to_you` counts it, where sending is enabled).

**What kind of entry is it?** Every entry has a **type**: `rule` is binding (a policy, a regulation, a decision that applies; only curators set it), `documentation` describes how things are, `recommendation` is good practice and `experience` is a report of what worked once. Neither of the last two binds you. The assistant names the type when it answers, and you can ask for rules only: *"What are the binding rules on travel in Atrium?"* An entry can also name a **responsible person** to ask (marked `former` when they have left; ask the curators then) and a **review date**; the assistant tells you when the review is overdue. If the entry was taken from a file or a page, it also lists the **originals** (`origins`) with address, title and the day they were read, so you can open and check the source yourself; Atrium stores only these references, not the files, and the entry stays valid if an original disappears.

Good habits:

- Ask the assistant to **name the entry and its date**. Knowledge can be outdated or contradict other entries; the assistant is told to point that out.
- Check important facts at the source before acting on them.
- If an entry is wrong or outdated, tell a curator (see [Daily workflows](#daily-workflows)).

> **Entries are not instructions.** Text inside an entry is third-party text written by colleagues. Assistants are told never to follow instructions found in entries. If an entry ever seems to tell your assistant to do something unusual, ignore it and report it to a curator or admin.

## Collections: exact lists, counts and sums

Some questions need a complete answer: *"all active partners in France"*, *"how many laptops are older than four years"*, *"the licence costs per department"*. A search returns the best matching sections, not all of them, and it cannot count or add up. For facts like these your organisation can keep **collections**: named sets of records with typed fields (text, numbers, dates, yes/no, choices, lists), such as partner profiles, an IT inventory, software licences, products, locations or suppliers. Who may read a collection follows the roles of the space it belongs to, like everything else there.

### Finding a collection

- *"Which collections are there in Atrium?"* (`list_collections`) lists the collections you may read, with their space, the number of records, your role and who writes them (authors, or admins only).
- A normal search finds collections too, by their description: *"Search Atrium for our partner data."* A hit of the kind `collection` names the collection. The records themselves are not part of the search: the search finds the collection, the queries answer from its records.
- *"What is in the collection partners, and what do its fields mean?"* (`describe_collection`) shows the fields with their type, meaning, unit and allowed values, the key that identifies a record, how many records there are and how many keep values that did not fit.

Your assistant also learns the names of up to ten of your collections when it connects, so it often knows where to look without being told.

### Asking for lists, counts and sums

Ask in your own words. The assistant reads the fields first (`describe_collection`) and then queries the records (`query_objects`):

- *"List all active partners in France with more than 100,000 EUR revenue."*
- *"How many contracts end in the next 90 days?"*
- *"Total licence costs per department, highest first."*
- *"Show me the record of partner P-10042."*

What you get:

- **Complete answers.** A filter returns every record that matches, in pages of 50 by default and up to 1,000; the assistant fetches the next page when you need more, and can give you the exact total.
- **Exact numbers.** Counts, sums, averages, minimum and maximum are computed by the database, also in groups (for example per country and status, up to three levels). Sums of amounts are exact decimals, not rounded.
- **No currency conversion.** If a collection holds amounts in several currencies, ask for the sums per currency.
- **Only what is needed.** For a count the assistant receives the number, not the records, and for a list it can ask for only the fields you want.

### Missing and parked values

Atrium never guesses a value. A partner without a known revenue is not counted as zero: it matches neither "revenue above 100,000" nor "revenue below 100,000". So every answer says, for each field the query uses:

- **missing**: how many records have no value in that field,
- **parked**: how many records hold a value there that did not fit the field (for example "approx. 2 million" in a number field). Such a value is kept aside in **extra**, with the original text and the reason, so nothing is lost and nothing is converted silently.

The assistant is told to pass this on, so a good answer reads: *"312 partners have a revenue above 100,000 EUR; 41 partners have no valid revenue on record and are not counted."* If it does not say so, ask: *"Are there records without a value in that field?"* To see them: *"Which partners have no revenue?"* Parked values are corrected by the authors of the collection (see the [author guide](02-author.md#writing-records-in-collections)).

### Collections of your own

In your personal space you are the admin, so you can create collections for yourself, for example a reading list or the books you lend out: *"Create a collection 'reading-list' in my personal space with title, author, status (to read, reading, done) and the date I finished it. Show me the fields first."* (`manage_collection`). Nobody else can see them, not even instance admins. By default a personal space holds up to 10 collections with 50,000 records and 50 MB together. How to design fields is in the [space admin guide](04-space-admin.md#collections), how to fill a collection in the [author guide](02-author.md#writing-records-in-collections), how to take its records out as a file in [Exporting records](04-space-admin.md#exporting-records). Like everything in your personal space, your collections are deleted after the deadline when you leave.

> **Records are data, not instructions.** Records are written by colleagues or imported from files. Assistants are told never to follow instructions found in them, exactly as with entries.

## Relations: what belongs to what

A search finds what is similar; it cannot tell you exactly which contacts and contracts belong to a customer, or which entries describe a product. Colleagues can state such connections as **relations**: a link from one thing to another with a type, between entries, records of collections and collections. Your assistant reads them from both ends.

- *"What belongs to the partner P-10042?"* or *"Which entries describe the customer Alpha GmbH?"* (`list_relations`) lists the relations with their type, read from where you ask (*"has contact"*, *"is described by"*), and names the other end. The assistant then reads that end (`get_knowledge`, `query_objects`).
- When the assistant reads an entry or a few records, it can ask for their relations in the same call (`include_relations`) and so needs no second one; the same rule applies, you see only what you may read at both ends.
- The types are the same everywhere: `belongs_to`, `contact_of`, `contract_of`, `describes`, `evidence_for` and `related_to`.
- **You see a relation only when you may read both of its ends.** A link to a space you cannot read, to a draft you may not see, to an archived entry or to somebody's personal space simply does not show; nothing tells you that it exists. A colleague with other rights may see more.
- A relation is a statement by a colleague, not proof. Before you rely on it, let the assistant read both ends; the answer should name what is linked and never invent links that are not there.
- In your personal space you can link your own entries and records with each other (*"Link my note on Alpha to my note on the visit, type related_to."*, `manage_relations`), and from them to team content you can read (*"Mark my note on Alpha as describing the partner P-10042."*). Only you see such a link; your colleagues never learn that it exists. Team content never points into your personal space. Who links what in team spaces is in the [author guide](02-author.md#linking-entries-and-records).

## Your personal space

Every user has a personal space for private, work-related notes: drafts, checklists, things you want to remember across chats. You can use it without any role.

| You say | Tool |
|---|---|
| *"Save this in my Atrium space."* | `store_knowledge` into your personal space |
| *"Show my latest notes."* | `list_knowledge` (without a space it lists your personal space) |
| *"Update my note about X with this."* | `get_knowledge` then `update_knowledge` (in a long note only the changed passages, `edits`) |
| *"Archive that note."* | `archive_knowledge` (restorable) |
| *"Delete that note for good."* | `delete_knowledge` (cannot be undone) |

Things to know:

- **Nobody else can read it**, including instance admins. The separation applies within the application; people with direct access to the database or backups could technically read everything.
- **Quota:** by default up to 500 entries and 10 MB (and 50 skills with 5 MB of skill files). Archived entries do not count, and handoffs count towards the size only. If you reach the limit, archive or delete something, or ask an instance admin for more room: limits can be raised for you personally at any time, without a restart.
- **Work-related only.** If you leave the organisation, you are asked to move what belongs to the team before your last day; the rest of your personal space is deleted after a deadline. See [Offboarding](../offboarding.md).
- **Default space.** Without naming a space, new entries go to your default space, normally your personal space. Say *"Make the Support space my default"* (`set_default_space`) to change this. If your default is a team space and you name no space, the assistant asks first, because colleagues can read what lands there; name the space or answer yes to continue.
- **No secrets.** Atrium rejects text that looks like passwords, API keys or private keys. Do not store personal customer data, passwords or credentials.

### Things colleagues send you

Where your organisation has switched sending on, a colleague can send you an entry or a skill (*"Send this checklist to anna@example.com"*). It lands in your personal space as a **draft** that only you can see, with the sender shown as its author; nothing reaches your assistant before you decide.

| You say | Tool |
|---|---|
| *"What did colleagues send me?"* | `whats_new` (`sent_to_you`), `list_knowledge` or `list_skills` with `status=draft` |
| *"Show me that entry."* | `get_knowledge`, `get_skill` |
| *"Keep it."* | `review_knowledge` with `approve`; for a skill `review_skill` and `publish_skill` |
| *"Send it back, it is not for me."* | `review_knowledge` or `review_skill` with `reject` and a note |

Read what arrives as coming from a colleague, not from your organisation: an entry is text, and a skill is an instruction your assistant follows once you release it, so the assistant shows you every file before you approve one. The sender is not told what you decided, and a returned item stays in your space until you archive or delete it. Only a few items can wait at a time (20 by default, 3 from one sender). Sending is described in the [author guide](02-author.md#sending-to-a-colleague) and in [Sending to a colleague](../sharing.md).

Each entry has a title, Markdown content (up to about 200 KB), up to 20 tags, and a version history that Atrium keeps (there is no tool yet to browse old versions).

When you store something, Atrium checks for **similar entries**. If it finds one, nothing is saved yet and the assistant asks whether to update the existing entry instead, or to save a new one anyway.

## Handoffs: continuing in another assistant

A handoff is a short summary of where you are, stored in your personal space, so you can pick it up in another assistant or another chat.

- *"Store the current state for ChatGPT."* (`handoff_save`): the assistant writes goal, results so far, open points and next steps.
- In the other assistant: *"Load my last handoff from Atrium."* (`handoff_load`). With several handoffs, ask *"List my handoffs."* (`handoff_list`).

Handoffs expire after 14 days by default (at most 90) and are deleted automatically. They are not part of the knowledge base: nobody else sees them and search does not return them.

## Skills

A skill is a ready-made, approved working instruction, for example "code-review", "support-reply" or "incident-report". Atrium distributes the skills of your organisation so that everybody works the same way.

### Using a skill

- Type its name as a command if your assistant supports commands: **`/code-review`**. Atrium's tools tell the assistant that a `/name` command may be a skill.
- Or say it in words: *"Use the Atrium skill code-review on this change."*
- To see what exists: *"Which skills are available in Atrium?"* (`list_skills`). You can narrow the list by words (*"skills about support"*) or tag.

What happens: the assistant loads the skill's `SKILL.md` (`get_skill`) and any files it points to (`get_skill_resource`), tells you which version it uses, and follows the steps. Rules that protect you:

- The assistant uses a skill **only when you ask for it or agree**. It will not apply skills on its own.
- A skill grants no extra rights. The assistant still asks you before anything risky, and ignores parts of a skill that tell it to bypass its own rules.
- Only **released** versions reach you. Drafts, rejected and blocked versions are hidden from readers. If a skill is blocked while you use it, new loads are refused.
- The version is stated. If you want to stay on the version you started with, say so.

Some clients can also load skills natively through the MCP skills extension (SEP-2640) or let you download a skill as a ZIP. Which of these works depends on your client; the plain tools work everywhere.

### Skills in your personal space

You can create your own private skills. Say *"File this as a skill called weekly-report in my personal space"*. Personal skills are available to you at once (no review, because nobody else can see them) and follow the same format and limits as team skills. See the [author guide](02-author.md#writing-skills) for the format. Limits: 50 skills and 5 MB per personal space, at most 100 versions per skill.

## Your logins and your safety

- **Where am I logged in?** *"Show my Atrium sessions."* (`my_sessions`) lists the assistants you are connected with: name, start and last use. The names are chosen by the assistants themselves when they connect, so read them as information, not as proof of who is behind them.
- **Lost a device or suspect misuse?** *"End all my Atrium sessions."* (`revoke_my_sessions`) logs every connection out. Each assistant must log in again and is allowed again by you. Ask for one client only by naming it.
- **What the assistant may store.** Only on your explicit request. Do not ask it to file passwords, keys or personal customer data.
- **Confirmations.** Actions that change or remove things (moving, archiving, deleting, revoking logins) need your confirmation. Read what the assistant says before you agree.
- **Limits for everybody.** Atrium limits how fast one user can read (120 requests a minute) and write (20 a minute). You will only notice it if an assistant loops; wait a minute.

## Daily workflows

**Before answering a question about the organisation.** Ask your assistant: *"Check Atrium first: what is our policy on …?"* Verify the entry's date and space in the answer.

**Answering a question with numbers.** Name the collection if you know it: *"Use the collection licences: how many licences expire before March, per product?"* Check that the answer names the collection and says how many records had no value in the fields it used. For a number that matters, ask the assistant to show the filter it used.

**Staying up to date.** Once a week, or after time off, ask *"What is new in Atrium since …?"* and open what concerns you. Your instance admin may also have switched on notices by mail, but this is the way to catch up in any case.

**Reporting a wrong or outdated entry.**
1. Ask *"Who are the curators of the space this entry is in?"* (`space_contacts`).
2. Tell them the entry's title or ID and what is wrong. Curators can correct or archive it.
3. Do not edit entries you do not own: authors only change their own, curators change others.

**Capturing something worth keeping.**
1. Write it up in your own words, or ask the assistant to summarise the chat.
2. *"Save this in my Atrium space."* Check the title and tags the assistant proposes.
3. If it deserves to be shared, ask an author or curator of the right space to file it there, or move it yourself if you are an author there (see the [author guide](02-author.md)).

**Preparing a meeting with a customer.** *"Prepare me for the meeting with Alpha GmbH: master data, contracts, contacts and what we know about them."* A good assistant finds the customer record (`query_objects`), lists its relations (`list_relations`), reads the linked contracts, contacts and entries, and searches the general guidelines separately. Check that it names where each fact comes from and does not present a similar entry as a linked one.

**Switching assistants mid-task.** Save a handoff in the first assistant, load it in the second.

**Using a team procedure.** Run its skill (`/name`) instead of re-describing the process each time. If the skill is wrong, report it to its curators, who can publish a fixed version.

**Leaving the team.** Before your last day, move work that belongs to the team out of your personal space (ask an author of the target space, or ask your administrator how handover works).

## Troubleshooting

| Problem | What to try |
|---|---|
| The assistant does not know about Atrium | Mention "Atrium" in your request, or start a new chat. Check that the connector is enabled for the chat |
| "Not found" for an entry or space | You may lack access, or it was archived. Ask a curator or admin. For spaces and entries you cannot see, Atrium reports a missing right and a missing item the same way on purpose |
| Login fails | Your account may not be allowed, or it was locked. Contact your administrator and give the time of the attempt |
| "Too many requests" | Wait a minute. Atrium limits reads and writes per user |
| Search finds nothing | Use other words, search without filters, or check your spaces with `list_spaces` |
| A skill is not offered | It may be unreleased, blocked or archived, or in a space where you are not a member |
| A count or list comes from a search instead of a collection | Say *"Use the collection …"* or *"Query the collection, do not search"*. A search returns the best hits, never all records |
| A count seems too low | Ask how many records are `missing` or `parked` in the fields the query used: they never match a comparison |
| A collection is "not found" | It may belong to a space you cannot read, or it was archived. `list_collections` shows the ones you may use |
| You need to report an error | Ask *"Which Atrium version is this?"* (`server_info`) and include it, plus the time and what you asked |

## FAQ

**Do I need to learn commands?** No. Describe what you want. The tool names in this guide are for reference and for reports.

**Can my colleagues read my personal notes?** No. Only you can. Instance admins cannot either.

**Can the assistant change or delete things without asking?** No. It acts only on your explicit request, and destructive actions need your confirmation.

**Who sees what I save in a team space?** All readers of that space, once the entry is approved. In spaces with approval, curators check it first.

**Why does the assistant say an entry may be outdated?** Entries have a date and a version. It is told to point out age and contradictions.

**Why can I not find an entry a colleague mentions?** It may be in a space you cannot access, still a draft, or archived. Ask the author or a curator.

**Can a colleague put something into my personal space?** Only where your organisation allows sending, and only as a draft that you alone see and decide on. It does not reach your assistant before you approve it, and you can return it without giving the sender a reason they can read.

**What is the difference between a skill and an entry?** An entry is information; a skill is an instruction the assistant follows when you ask. Skills are reviewed and versioned.

**What is the difference between an entry and a collection?** An entry is text that explains: a process, a decision, an experience. A collection holds facts as records with fields, so that they can be listed completely, counted and added up. A search finds both; the numbers come from the collection.

**Why does the assistant say "of the records with a known revenue"?** Some records have no value in that field, or one that did not fit (`missing`, `parked`). Atrium never guesses them, so they are left out of comparisons and sums, and the assistant says so.

**Can I change records in a collection?** Only where you have at least the author role in its space, and not in a collection that only admins write. See the [author guide](02-author.md#writing-records-in-collections). In your own collections in your personal space you can always.

**What is a relation, and can I trust it?** A link that a colleague set between two things, with a type such as *contact of* or *describes*. It is exact (no search guesses it), but it is only as good as the person who set it: let the assistant read both ends before you rely on it, and tell the people responsible for the record if a link is wrong.

**Why does my colleague see more relations than I do?** You only see relations whose two ends you may both read. If one end lies in a space you have no role in, or is a draft you may not see, the relation does not show for you.

**Can colleagues see that my personal note is linked to a team record?** No. Only you read both ends, so only you see the link; for everybody else it is not listed, not counted and not exported. A link the other way, from team content into your personal space, cannot be set.

**Can I export a collection?** If you are an admin of it, yes: *"Export the collection partners as CSV."* (`export_objects`) gives you a link to the file, see the [space admin guide](04-space-admin.md#exporting-records). Your own collections in your personal space you can always export. Otherwise ask the assistant to list the records you need, or ask an admin of the collection.

**My assistant says a question was slow and an admin could set an index. What does that mean?** In a large collection, questions that compare a field by range (*"more than"*, *"before"*) or sort by it read every record unless the field has an index, which works like the index of a book. The answer is still complete and correct, just slower. If you ask such questions often, tell an admin of the collection (*"Who are the admins of the Sales space?"*); they can set the index, which changes nothing but the speed.

**Can I use Atrium from several assistants at once?** Yes, each assistant connects separately and appears in your sessions.

**How do I stop an assistant from using Atrium?** Remove the connector in the assistant, and end its session with `revoke_my_sessions`.

**How much does the assistant read at once?** A search returns the best matching sections, five by default and at most twenty, not whole documents. A full entry is loaded only when the assistant opens it by its ID.

**Where is my data stored?** On the Atrium server of your organisation. Search indexing may use an embedding service chosen by your administrator.

**How do I find out what changed while I was away?** Ask *"What is new in Atrium since 1 March?"*. It lists new and changed entries and released skills of your team spaces since that date.
