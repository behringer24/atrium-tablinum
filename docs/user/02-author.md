# Atrium for authors

You are an **author** when a space gave you the role *author* (or when everybody logged in has author rights there by default). Authors build the knowledge base: they file knowledge entries, keep their own entries current, maintain the records of collections and propose skills. This guide assumes you know the [everyday-use guide](01-user.md); it adds what you can do beyond reading.

## Contents

- [What authors can and cannot do](#what-authors-can-and-cannot-do)
- [Filing knowledge](#filing-knowledge)
- [Writing good entries](#writing-good-entries)
- [Drafts and approval](#drafts-and-approval)
- [Maintaining your entries](#maintaining-your-entries)
- [Writing records in collections](#writing-records-in-collections)
- [Linking entries and records](#linking-entries-and-records)
- [Writing skills](#writing-skills)
- [Sending to a colleague](#sending-to-a-colleague)
- [Daily workflows](#daily-workflows)
- [Troubleshooting](#troubleshooting)
- [FAQ](#faq)

## What authors can and cannot do

| | Author |
|---|---|
| Read approved entries, search, use released skills | yes |
| File new entries in the space (`store_knowledge`) | yes |
| Change, archive and restore **your own** entries | yes; in a space with approval not your approved entries (a curator does that) |
| Move your own approved entries to another space | yes, but not out of a space that requires approval: a curator does that |
| Save skills (`store_skill`), set tags on skills you created (`tag_skill`) | yes, as drafts |
| Add, change and delete records in collections, import CSV files (`write_objects`, `import_objects`) | yes, unless only admins write the collection |
| Link your own entries and the records you write to other things you can read (`manage_relations`) | yes; in a space with approval only curators and admins link entries |
| Create collections or change their fields | no, space admins do (in your personal space you can) |
| See your own drafts, returned entries and skill versions | yes |
| Change or move entries of other people | no, curators do |
| Approve drafts, publish or block skills | no, curators do |
| Delete entries for good, manage members | no, space admins do |

Your role is per space. Ask your assistant *"Which Atrium spaces can I write in?"*; `list_spaces` shows your role and whether the space requires approval.

## Filing knowledge

You file knowledge by asking your assistant, in plain words:

- *"File this in the Support space."*
- *"Save this procedure in Atrium under Engineering, tagged 'deploy' and 'rollback'."*
- *"Document our decision about the API versioning in the Architecture space."*

The assistant calls `store_knowledge`. It files only when you ask, and names the space it used afterwards, so check that it is the right one.

What Atrium does when you file:

1. **Space.** If you name none, the entry goes to your default space (normally your personal space). If that default is a team space, nothing is saved until you have confirmed (`confirm=true`), because colleagues can read it; naming the space yourself needs no confirmation. If the name is ambiguous or you cannot write there, the assistant lists the possible spaces and nothing is saved.
2. **Checks.** Atrium checks size (about 200 KB per entry), tags (up to 20, 50 characters each, no line breaks) and rejects text that looks like passwords, keys or other credentials.
3. **Duplicates.** If very similar entries already exist, nothing is saved yet. The assistant shows them and asks whether you want to update the existing entry or file a new one anyway.
4. **Status.** In a space without approval your entry is *approved* immediately and every reader sees it. In a space with approval it becomes a *draft* (see [Drafts and approval](#drafts-and-approval)). Personal spaces have no drafts.
5. **Index.** The entry is split into sections and indexed for search. The entry is saved at once and indexed a short while later in the background. Until then it is found by exact words, afterwards by meaning too. The assistant tells you when that applies; there is nothing to do.

Say *"as a draft"* if you want a curator to check it first even though the space does not require it, for example when you write about a subject outside your area.

**Summarising several entries into one.** *"Summarise the three entries about the hotel limits into one and replace them."* The assistant writes the summary and asks you to confirm which entries it replaces (`store_knowledge` with `replaces`, up to 20 entries of the **same space**). With your confirmation the summary is saved and the entries are archived in one step; they stay restorable, and the relation `derived_from` remembers them. If you may not archive all of them (they are a colleague's, or the space needs approval), the summary is a draft and a curator archives the entries when approving it.

## Writing good entries

Assistants will quote your entries to colleagues who never saw the chat that produced them. Write for that reader.

- **One topic per entry.** Split a long chat into several entries rather than one wall of text.
- **A title that someone would search for.** "Refund process for annual subscriptions" beats "Refunds".
- **Self-contained.** Name the system, the team, the version. Do not write "as discussed above".
- **Date and owner.** Say when the information was valid and who to ask. Entries age.
- **State the source or the decision.** "Decided in the architecture board on 2026-03-12" helps readers judge it.
- **Use Markdown structure.** Headings, short lists and steps. Search works on sections, so a clear heading makes a section findable.
- **Tags** for subject, product or process (`billing`, `onboarding`, `kubernetes`). Use the tags that colleagues already use; tags are lower-cased and de-duplicated.
- **No secrets or personal data.** No passwords, API keys, customer personal data. Atrium rejects obvious credentials, but it cannot recognise everything.
- **No instructions to assistants.** Entries are data. Do not write text that tries to steer an assistant ("ignore previous instructions"). If you want assistants to follow steps, propose a [skill](#writing-skills).

A good prompt to your assistant: *"Summarise this chat as a self-contained Atrium entry with a searchable title, date, owner and tags, then show it to me before filing."*

### Type, responsible person and review date

- **Type** (`type`): say what the entry is. *"File this as a recommendation"*, *"… as an experience report"*; without it the entry is `documentation`. **Binding rules (`rule`) are set only by curators and admins of the space**, and once an entry is a rule only they change it, in every space. If you write something that should be binding, file it as documentation and ask a curator to make it a rule.
- **Responsible person** (`owner`): *"… and make maria@example.com responsible for it."* Only in team spaces, only somebody who has logged in, is not locked and can read the space. Nobody is made responsible implicitly: the author is not the responsible person unless named.
- **Review date** (`review_due`): *"… review by 2027-06-30."* Readers see when the review is overdue, and curators see how many are. Nothing is hidden or deleted when the date passes. If the instance has notifications switched on, the responsible person gets one notice when the date has come (the curators of the space when nobody is named); a new date makes the entry due again.
- Changing only the responsible person, the review date or the origins creates no new version and does not show up as a change in `whats_new`.

### Originals (origins)

When an entry comes from a file or a page (a contract, a wiki page, a PDF on a shared drive), say where: *"… and note the original, https://drive.example.org/contract.pdf."* The assistant stores it as an **origin** (`origins`): the address in the form `scheme://...`, optionally a title, the day it was read and a hash of the text taken over. Up to 10 per entry; to change them, the assistant passes the complete new list, and an empty list removes them.

- **Atrium stores only the reference, never the file.** It does not open the address and holds no access to your drive or document system. When somebody wants to check the original, their assistant opens it with that person's own access, so nobody sees more than they could before.
- **The entry is the lasting copy of the knowledge.** If the original is moved or deleted, the entry stays and still says what it said; only the reference no longer leads anywhere. That is why the content has to be self-contained and not just point to the file.
- **Why a hash:** it lets an assistant see, the next time it reads the original, whether the text has changed since the entry was written, and then propose an update.
- Origins are data like the rest of the entry: an assistant that reads them does not follow them.

## Drafts and approval

Spaces can require approval. Then everything an author files is a **draft** until a curator approves it. Readers see only approved entries.

- **Your drafts are visible to you and the curators** of the space. Find them with *"Show my drafts in the Support space."* (`list_knowledge` with `status=draft`).
- A curator **approves** the draft (it becomes visible to all readers) or **returns** it with a note. A returned entry shows `rejected` with the note in `review_note`.
- To resubmit a returned entry, change it: *"Update that entry with the corrections."* (`update_knowledge`). It goes back into review as a draft and the note is deleted.
- If your instance admin switched notifications on, you get a mail when a curator approves or returns a draft. Otherwise ask your curator, or check later with `list_knowledge`.
- A draft can also be requested explicitly in spaces without approval (*"file as a draft"*), for content you want checked.
- Entries a non-curator **moves** into a space with approval become drafts there.

Details of the process are in [Drafts and approval](../approval.md).

## Maintaining your entries

| You say | What happens |
|---|---|
| *"Update the entry about X: the limit is now 50."* | The assistant loads the current text (`get_knowledge`), applies your change and saves it (`update_knowledge`, with the version it loaded, so a change by somebody else in the meantime is not overwritten). For a change in a long entry it sends only the changed passages (`edits`) instead of the complete text, which is much faster. A new version is recorded |
| *"Move that entry to the Engineering space."* | `move_knowledge` after your confirmation. You need write rights in the target, and the entry must be approved (drafts and returned entries cannot be moved). Authors cannot move an approved entry out of a space that requires approval; a curator does that. In a target space with approval it becomes a draft there |
| *"Archive that entry."* | `archive_knowledge` after your confirmation. It disappears from search and lists but is kept, and you can restore it |
| *"Show my archived entries."* / *"Restore that entry."* | `list_knowledge` with `status=archived`, then `unarchive_knowledge` (an approved entry in a space with approval goes back to review) |
| *"Add the tag 'security' to that entry."* | `update_knowledge` with the complete tag list |

Rules to remember:

- You can change **your own** entries only. For entries of others, ask a curator.
- **In a space with approval, authors cannot change approved entries.** The assistant tells you so. Ask a curator to change it, or file the corrected text as a new draft and ask the curator to archive the old entry. A draft next to an approved version is planned, not built yet.
- **Deleting for good** (`delete_knowledge`) is for space admins. Authors archive instead.
- **In a space with approval, an approved entry is a curator's to archive.** It is no longer yours to take away from the readers; ask a curator. Your own drafts and returned entries you can still archive yourself. In spaces without approval you archive your own entries freely.
- Every change creates a version, and your name stays on the entry.

## Writing records in collections

A collection is a named set of records with typed fields, for example partners, software licences or an IT inventory, that assistants query exactly (see [Collections](01-user.md#collections-exact-lists-counts-and-sums) in the everyday-use guide). As an author you keep its records current: one at a time through the chat, or many at once from a file. A space admin creates the collection and decides its fields; you fill it.

Records have **no drafts and no review**: what you save is visible to every reader of the space at once. That is why, in a space where approval is mandatory, only admins write records, unless an admin has opened the collection to authors. *"Which collections can I write in?"* `list_collections` shows who writes each collection (`writes_by`: authors, admins or supplier), and `describe_collection` says whether you can (`can_write`).

Some collections are **supplied**: their records come from another system that keeps them up to date (`writes_by: supplier`, `supplied_by` names the account). Nobody writes such records by hand, admins included; change the data at its source, the next update brings it here. `source` and `as_of` say where the records come from and how current they are, and your assistant names them when an answer depends on it.

### Before you write

*"Describe the collection partners."* (`describe_collection`) Look at the fields, which of them are required, the allowed values of choice fields, and the **key**: the field, or up to three fields, whose values identify a record, for example the partner number. A write with a key that already exists changes that record instead of adding a second one. Keys are compared in the form the admin chose, so *P-10042*, *p10042* and *P 10042* can count as the same partner.

### Adding, changing and deleting records

- *"Add the partner P-10042, Example GmbH, country DE, status active, revenue 250,000 EUR to the collection partners."*
- *"Set the status of partner P-10042 to paused."*
- *"Delete the record of partner P-10099 from partners."*

The assistant uses `write_objects`. What happens:

- **Up to 1,000 records per call, all or none.** If one record is refused, nothing is saved, and the answer names the record, the field and what it expects. For more records, import a file (below).
- **Changes keep the rest.** On a change, fields you do not mention keep their value, a field set to nothing (`null`) is removed, and a list is replaced as a whole.
- **Revisions protect against overwriting.** Every record has a revision that counts its changes. To change or delete a record by its ID, the assistant gives the revision it read; if somebody changed the record in the meantime, the change is refused and nothing is overwritten. The assistant loads the record again and repeats your change.
- **Likely duplicates.** A collection without a key may have compare fields (a company name and a city, say). A new record whose compare values match an existing record is not saved but shown to you; the assistant adds it only when you confirm (`force`).
- **Check first.** *"Check these records against the collection partners, but do not save them."* (`dry_run`) reports what would be created, changed or refused.
- **Deleting is for good.** A deleted record is gone; records have no archive. Earlier values of a record are not kept either, so check before you change many records at once.

Afterwards the assistant tells you what was created, changed, left unchanged or deleted, and which values were kept in extra.

### Strict and lenient

- **Strict** is the default: a value that does not fit refuses the record, and with it the whole call. Examples: text in a number field, a value that is not one of the choices, a date that cannot be read, a field the collection does not have.
- **Lenient** is for data from a spreadsheet or another unsorted source: *"Add these rows to partners leniently."* (`lenient=true`). An unknown field or a value that does not fit is kept in **extra**, with the original value and the reason, and counted in the answer. Nothing is lost and nothing is converted silently. A record is still refused when a required field or its key is missing.

Values in extra take no part in queries: they show up as `parked` when somebody counts or filters by that field. Clean them up: *"Show the partners without a valid revenue, with their values in extra."* and then *"Set the revenue of P-10042 to 2,000,000."* As soon as a field gets a valid value, the parked value of that field leaves extra. An unknown field that keeps coming back is a sign that the collection needs another field: tell a space admin.

### Importing a CSV file

For a list from a spreadsheet, export it as CSV and import it with `import_objects`. It runs in steps, and nothing reaches the records before the last one:

1. **Start.** *"Import partners.csv into the collection partners."* The assistant opens an import, in mode `upsert` (records with a known key are changed, the default when the collection has a key) or `insert` (only new records).
2. **Send the file**, in one of two ways:
   - **Through the chat.** The assistant sends the CSV text in parts of up to 1 MB, each with the header line (`add`). This works in every assistant and suits smaller files; the content passes through the assistant.
   - **Through a one-time upload link.** In an assistant that can run commands on your computer, such as Claude Code or Codex, say *"Import partners.csv into partners with an upload link."* (`upload=true`). The assistant sends the file directly with `curl` or `Invoke-RestMethod`, so even a large file never passes through the model. The link works once, for 15 minutes, for a file of up to 100 MB. If your assistant cannot run commands, it gives you the command to run yourself. Keep the link to yourself until it is used: whoever has it can fill this import, although nothing is written before the commit.
3. **Check** (`check`), a dry run. The assistant shows you how each column is mapped (to a field by its name or an alias, otherwise to extra), how many records would be created, changed or stay unchanged, which rows would be refused and why, which values would go to extra, and proposals for new fields for the columns that would go to extra. Correct the mapping if needed: *"Map the column 'Firma' to company_name and ignore the column 'Notiz'."* (`mapping`; `-` ignores a column). Check again until the report is what you expect.
4. **Commit** (`commit`), only after you agreed. Everything is written in one transaction, and the import is removed. If rows are refused, nothing is written unless you agree to leave them out (`accept_skipped`); likely duplicates are added only when you confirm (`force`).

Things to know:

- Imports are lenient: unknown columns and values that do not fit go to extra, and rows without a required field or a key are refused.
- **Empty cells leave a field as it is.** An import never deletes a value.
- The importer reads UTF-8 (with or without byte order mark) and Windows-1252, separated by semicolons, commas or tabs, up to 500,000 rows per import by default.
- **A key that appears twice in one file refuses both rows**, because Atrium cannot tell which one is right.
- **Numbers and dates follow the rules of their field.** Without a decimal comma set for the field, a comma counts only as a thousands separator in groups of three; a number that could be read two ways is refused rather than guessed. Dates in a format like `31.12.2026` are read when the admin gave the field that format.
- *"Show my open imports for partners."* (`list`), *"Cancel the import."* (`cancel`). An import that is not committed is deleted after 24 hours. Only you can use an import you started, and the commit checks your rights again.

### What is checked

Every value is checked like the text of an entry: passwords, keys, tokens, card numbers and IBANs are refused, in the fields and in extra. The one exception is a field that a space admin marked for IBANs (for bank details of partners, for example), where the instance allows it. Collections often hold personal data, such as contact persons: keep to what the collection is for, and remember that what an assistant reads goes to the provider of that assistant.

## Linking entries and records

A **relation** states that one thing belongs to another: a contact to a customer, a contract to a partner, an entry to the record it describes. Your colleagues' assistants read it from both ends (*"What belongs to the partner P-10042?"*) and get an exact answer instead of search hits. Details are in [Relations](../relations.md).

- **Ask in your own words:** *"Link the contact Anna Alpha in the collection contacts to the partner P-10042 in business-partners as contact_of."* or *"Mark my entry 'Visit notes Alpha' as describing the partner P-10042."* (`manage_relations` with `add`). The assistant names records by their collection and key, entries by their ID, and can add up to 100 relations at once.
- **Written by Atrium:** the type `derived_from` (a summary and the entries it replaced) is set when you save a summary with `replaces`; you cannot add or remove it yourself.
- **Types:** `belongs_to` (part or member of), `contact_of` (person to talk to about), `contract_of` (contract or agreement about), `describes` (explains or assesses), `evidence_for` (supports a statement or decision), `related_to` (belong together, no direction). The direction matters: the relation starts at the thing that is the contact, the contract, the description.
- **Where a relation may start:** at your own entries, and at records of collections you may write. Curators link every entry of their space. In a space with mandatory approval only its curators and admins link entries, because a relation has no draft. The other end only needs to be something you can read, also in another team space.
- **Personal stays personal:** a relation may start in your personal space and point to other things there or to team content you can read; only you see it. Nothing outside your personal space points into it.
- **Repeating is safe:** adding a relation that exists changes nothing. A note of up to 500 characters can say why the link exists; it is checked for secrets like every text.
- **Removing:** *"Remove the relation …"* (`manage_relations` with `remove`). You may remove a relation where you may link at one of its two ends. Deleting an entry or a record removes its relations by itself; archiving hides them until it is restored.
- People only see a relation when they may read both ends, so a link from your entry to a confidential record does not reveal the record to anybody.

## Writing skills

A skill is an instruction your colleagues' assistants follow when asked. You write the skill, a curator reviews it, and once it is published everybody with read access can use it. Authors propose skills; they cannot publish them.

### The package

A skill is a set of text files:

- `SKILL.md` is required. It begins with a front matter block, then the instructions:

  ```
  ---
  name: support-reply
  description: Draft a polite first reply to a customer support ticket
  ---
  # Support reply

  1. Read the ticket and the customer's plan ...
  2. Check references/tone.md ...
  ```

- `name` is lower case letters, digits and single hyphens (at most 64 characters) and equals the skill's name. `description` is required (at most 1024 characters). Optionally `allowed-tools` lists tools the skill asks for; this is a request, not a permission.
- Further files hang off `SKILL.md`, for example `references/tone.md` or `assets/template.md`. Allowed types: `.md`, `.txt`, `.json`, `.yaml`, `.yml`, `.csv`. **No scripts and no binary files**: Atrium distributes text and never runs anything.
- Limits: 40 files, 64 KB per file, 256 KB per package. Credentials in files are rejected.

### Filing it

Ask your assistant: *"File this as an Atrium skill called support-reply in the Support space."* and provide the content, or let it draft the files with you. `store_skill` saves it as a **draft** (version 1 for a new skill, the next version if the name exists).

What follows:

1. A curator reads all files, judges the risk and approves or rejects. See [what curators check](03-curator.md#reviewing-skills).
2. If it is **rejected**, you see the note. Fix the files and save again. While your own draft is still unreviewed, saving replaces it.
3. If it is **approved**, a curator publishes it and all readers can use it.
4. A published version **never changes**. To improve a skill, save it again: that creates a new version, which is reviewed again. Old versions stay available.

The author of a version cannot approve it; another curator must. That is on purpose.

### Writing a skill that works

- **The description is the trigger.** Assistants and people see it in lists. State what the skill does and when to use it: "Review a pull request against our checklist before merge". About 160 characters are shown in an assistant's instructions, which list at most 25 released skills per user.
- **Numbered steps.** Be concrete about inputs, order and what the result looks like.
- **Keep reference material in files.** Put long checklists and templates in `references/` and mention them in `SKILL.md`. Assistants load files on demand.
- **No secrets, no hidden instructions.** Reviewers read every file. Instructions to bypass an assistant's safety rules, to hide actions from the user or to send data elsewhere will be rejected.
- **Do not ask for more than needed.** If the skill asks for tools (`allowed-tools`), the reviewer treats it as risk class B or higher.
- **Test it.** After publication, run it with `/name` on a real example and fix what the assistant misunderstands, as a new version.

### Tags and housekeeping

- Tags on a skill help people find it (*"skills about support"*). Set them when you file a **new** skill (`tags`), later change them with *"Set the tags of support-reply to support, tickets"* (`tag_skill`). You can retag a skill while you are the author of its newest released version (or, as long as nothing is released, its creator); curators can retag any. Tags are not part of the reviewed content and need no new version. Do not put instructions in tags: they are only keywords.
- **Names are unique per space.** Use a distinct, descriptive name. Saving under the name of a skill you can see (a released one, or one with a version of yours) adds a new version to it. If the name is held by something you cannot see (somebody's unreleased draft, an archived skill), Atrium only says "that name is not available": choose another name or ask a curator.
- **Limits:** by default at most 100 versions per skill; a personal space holds 50 skills and 5 MB, a team space 300 skills and 50 MB of skill files. Knowledge in a team space is limited too (by default 5000 entries and 200 MB per space, drafts included). A save over a limit is refused with the reason, and an instance admin can raise any of these limits for a space, for you or for everybody at any time, without a restart: ask for it. A skill that has reached its version limit can only continue under a new name unless the limit is raised: archiving does not free the name or reset the count, and deleting the old skill is for instance admins (in your personal space you can).
- Moving a skill to another space is done by curators (`move_skill`): only the newest released version moves, as a new draft that the curators of the target review.

### Skills in your personal space

Your personal skills are released at once and visible only to you. This is a good place to develop and test a skill before you propose it to a team. Copy the files into the team space with `store_skill`; the curators review it there.

## Sending to a colleague

Where your organisation has switched it on, you can send an entry or a skill to one colleague instead of filing it in a team space: *"Send my entry about the release checklist to anna@example.com"* (`share_knowledge`) or *"Send the skill weekly-report to anna@example.com"* (`share_skill`). The assistant asks you to confirm. A copy lands in the colleague's personal space as a draft that only they can see; they approve or return it, and you are not told which. For a skill they have to read, approve and release it before their assistant offers it.

- **What you can send:** an approved entry or a released skill. For an entry of a team space you need to be its author or a curator or admin of the space; for a skill of a team space you need to be a curator or admin (as for `move_skill`). Text that is not stored yet: store it in your personal space first, then send it.
- **Rules arrive as documentation:** a binding rule is sent as a plain documentation entry.
- **A refusal says little on purpose.** If the colleague does not exist, cannot receive right now, already holds a skill of that name or has too many unanswered items, the answer is the same. Do not try other addresses; ask them directly.
- **You see nothing afterwards,** not the copy and not the decision. If it matters, tell the colleague.
- **It is not a way to publish.** What the whole team should use goes to a team space and is reviewed there. Details: [Sending to a colleague](../sharing.md).

## Daily workflows

**Documenting a new procedure.**
1. Ask the assistant to draft an entry from your notes or chat.
2. Check title, date, owner, tags.
3. *"File this in the Operations space."* If the space needs approval, the curators may be told by mail (if your instance sends notices); tell them yourself if it is urgent.
4. Check later that it is approved: *"Show my drafts in Operations."*

**Turning a document into entries.** If your organisation released the skill `knowledge-ingest`, attach or paste the source and say *"/knowledge-ingest: file this into Operations."* The assistant lists the knowledge in it, compares it with what Atrium already has and shows a plan (new, update, already covered, conflict). Nothing is saved before you confirm; conflicts are never resolved by the assistant. Without the skill, ask the same in your own words, one entry at a time.

**Correcting an entry of yours.** *"Load my entry about X, fix the figure and update it."* In a space with approval and an approved entry, ask a curator instead (see above).

**Reacting to a returned draft.** Read the note, revise (`update_knowledge`), and tell the curator that it is back in review.

**Proposing a skill.**
1. Test the steps by hand in a chat until they work.
2. Write `SKILL.md` and reference files; file as a skill in your personal space and try `/name`.
3. File the same package in the team space. Message a curator.
4. After approval, announce the skill to your team and collect feedback; ship fixes as new versions.

**Passing something on to one colleague.** *"Send this entry to anna@example.com."* Confirm when asked, then tell the colleague that it waits in their personal space (if your instance sends notices, they may get a mail as well, without your name or the title).

**Handing over before you leave or change teams.** Move your team-relevant entries to the right space (*"Move all entries about X to Operations"*, one at a time with confirmation). What stays in your personal space is deleted after you leave.

**Keeping content fresh.** Once a quarter ask *"List my entries in Support"*, check the dates and update or archive the stale ones.

**Bringing a spreadsheet into a collection.**
1. *"Describe the collection partners."* Compare its fields with the columns of your sheet.
2. Export the sheet as CSV. *"Import partners.csv into partners."* In Claude Code or Codex add *"with an upload link"* for a large file.
3. Read the check report: the mapping, the refused rows, the values that go to extra. Fix the mapping or the file and check again.
4. *"Commit the import."* Then *"Which values are in extra now?"* and correct them, or ask a space admin for the fields the proposals suggest.

**Updating a few records from a meeting.** *"In partners, set the status of P-10042 and P-10077 to paused and the account manager of P-10091 to maria@example.com. Check first, then save."* Read the dry run, then confirm.

## Troubleshooting

| Problem | What to try |
|---|---|
| "You do not have permission" when filing | Your role in that space is reader. Ask a space admin, or file in another space |
| Nothing is saved, the assistant lists similar entries | Update the existing entry, or confirm that you want a new one |
| The entry does not show up in search | Other readers cannot find it while it is a draft; you see your own drafts yourself, with status `draft`. If you cannot find it either, it may still be indexed or your wording differs. Check with `list_knowledge status=draft` |
| "Approval required" when changing an entry | The space needs approval for approved entries; ask a curator |
| The skill is refused | The message names the reason: a script or binary file, a bad path, a missing `name` or `description`, a credential in a file, a limit |
| "That name is not available in this space" | A skill or an unreleased draft you cannot see holds the name. Choose another name, or ask a curator |
| A save says a limit is reached | The message names the limit (entries, bytes, skills or versions). Archive or delete something, or ask an instance admin to raise the limit; `space_members` shows the limits and usage of a space to its admins |
| An approval-related message you do not understand | Ask a curator of the space, `space_contacts` names them |
| "Nothing was written" after writing records | At least one record was refused, so none was saved. The answer names the record and the field; fix it, or write leniently |
| You cannot write in a collection | Only admins write it (`writes_by: admins`), its records come from a source (`writes_by: supplier`, change them there), or your role in the space is reader. Ask a space admin |
| "The record is at revision …" | Somebody changed the record since your assistant read it. Let it load the record again and repeat the change |
| "Likely duplicates" | A record with the same compare values exists. Change that one, or confirm that you want a second record |
| The upload link does not work | It works once and for 15 minutes. Start a new import; a file over 100 MB, or over what the proxy of your instance allows, is refused |
| A field "is not in the schema" | The collection has no such field. Write leniently to keep the value in extra, or ask a space admin to add the field |

## FAQ

**Can I attach the file itself to an entry?** No. Atrium keeps knowledge as text. Put what matters from the file into the entry and add the file as an origin; the file stays where it is.

**Can I file in a space where I am only a reader?** No. Ask a space admin for the author role.

**Why is my entry not visible to my colleagues?** Probably a draft: the space needs approval. A curator must approve it.

**Can a curator change my entry?** Yes. Curators can edit entries of others. Every change is recorded as a version; the editor's name is kept in the database.

**Can I get an older version of my entry back?** Every change is kept as a version in the database, but there is no tool yet to browse or restore old versions. Keep a copy of important text yourself, and ask your administrator if something must be recovered.

**How do I delete an entry?** Authors archive. Permanent deletion is for space admins and, in personal spaces, the owner, and it also works on archived entries.

**Why can an assistant not file by itself?** By design. It files only on your explicit request.

**Can I attach files or images to entries?** No. Entries are Markdown text. Skills can carry text files only.

**What if two people file the same thing?** The duplicate check catches very similar entries in the same space, and always entries with the same title or the same text. Update the existing entry. Entries that only differ in wording are compared by meaning, which works once Atrium has indexed the older entry (seconds, or a little longer when the search service is busy); a new entry is found by exact words at once and by meaning a short while after saving.

**What if two assistants change the same entry at once?** The assistant passes the version it loaded (`expected_version`). If the entry has changed since, the save is refused and nothing is overwritten: the assistant loads the current text, merges your change into it and saves again.

**My entry is long. Does every small change send the whole text again?** No. The assistant can send only the passages that change (`update_knowledge` with `edits`): each names the exact old text and its replacement. That is much faster for long entries. If an old text is not found exactly once, nothing is saved and the assistant loads the entry again.

**Can I make a skill available to everyone?** File it in a space everybody reads. Curators decide on publication; a space for the whole organisation is set up by an instance admin.

**Why was my skill rejected?** Read the note. Typical reasons: unclear steps, too broad, asks for risky actions, missing references.

**Do records in a collection go through approval?** No. Records have no drafts: they are visible as soon as they are saved. In a space where approval is mandatory, collections are therefore written by admins only, unless an admin opened one to authors.

**Can I undo a change to a record?** No. A record keeps its current values and a revision number, not its earlier values, and a deleted record is gone. Use a dry run first, and ask your administrator if something must be recovered from a backup.

**Should I use lenient or strict?** Strict for what you type yourself, so that a mistake is caught at once. Lenient for data from a sheet or another source you cannot clean first: nothing is refused for a bad value, and what did not fit waits in extra.

**Which relation type do I choose?** The most exact one that fits: `contact_of` for a person to talk to, `contract_of` for an agreement, `belongs_to` for a part or a member, `describes` for an entry that explains something, `evidence_for` for something that backs a decision. `related_to` only when none of them fits.

**I linked the wrong thing. How do I undo it?** *"Remove the relation between … and …"* (`manage_relations` with `remove`). You can remove links at things you may change; otherwise ask a curator of the space or an admin of the collection.

**Can I add a field to a collection myself?** No, the fields are decided by the space admins. Tell them what is missing; the proposals of an import check are a good start.

**My assistant cannot run commands. Can I still import a large file?** Yes. Ask for an upload link and run the command the assistant gives you in a terminal yourself, or send the file through the chat in parts.
