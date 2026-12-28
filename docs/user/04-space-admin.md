# Atrium for space admins

A **space admin** looks after one team space: who belongs to it and with which role, its collections of structured records, and the last line of decisions that curators cannot take (lifting a skill block, deleting for good). This guide assumes you know the guides for [everyday use](01-user.md), [authors](02-author.md) and [curators](03-curator.md): a space admin has every right of a curator in the space.

Do not confuse the two admin roles. A **space admin** manages **one** space. An **instance admin** runs the whole Atrium instance, counts as admin in every team space and has the `admin_*` tools ([guide 5](05-instance-admin.md)). Some settings of your space can only be changed by an instance admin; the table below says which.

## Contents

- [What space admins can and cannot do](#what-space-admins-can-and-cannot-do)
- [Members, roles and groups](#members-roles-and-groups)
- [Choosing roles](#choosing-roles)
- [Spaces below other spaces (Pro)](#spaces-below-other-spaces-pro)
- [Lifting blocks and deleting](#lifting-blocks-and-deleting)
- [Taking a space's knowledge out](#taking-a-spaces-knowledge-out)
- [Collections](#collections)
- [Settings only instance admins change](#settings-only-instance-admins-change)
- [Daily and periodic workflows](#daily-and-periodic-workflows)
- [Troubleshooting](#troubleshooting)
- [FAQ](#faq)

## What space admins can and cannot do

| | Space admin | Instance admin |
|---|---|---|
| Everything curators can do in the space | yes | yes |
| See who belongs to the space (`space_members`) | yes | yes |
| Add or change members, users and groups (`space_add_member`) | yes | yes |
| Remove members (`space_remove_member`) | yes | yes |
| Arrange spaces below each other (`admin_space_parent`, Pro) | yes, in spaces you administer | yes |
| Give a collection members of its own, close it to the space (Pro) | yes, in collections you administer | yes |
| Lift a skill block (`unblock_skill`) | yes | yes |
| Delete entries for good (`delete_knowledge`) | yes | yes |
| Create collections, change their settings and fields, undo a migration, archive and delete them (`manage_collection`) | yes | yes |
| Mark a text field of a collection for IBANs | yes, once an instance admin switched IBAN fields on | yes, likewise |
| Set and remove indexes on fields of a collection, to make slow queries fast (`manage_collection` with `index`) | yes, within the limits of the instance | yes |
| Export the records of a collection as a CSV, JSON or ZIP file (`export_objects`) | yes | yes |
| Link entries of the space (also in a space with approval) and the collections you administer (`manage_relations`) | yes | yes |
| Delete skills (`delete_skill`) | no | yes |
| Publish skills of risk class C | no | yes |
| Create a space, change its name, description, approval requirement or default role | no | yes (`admin_create_space`, `admin_update_space`) |
| Archive or restore the whole space | no | yes (`admin_archive_space`, `admin_restore_space`) |
| Delete an empty space for good | no | yes (`admin_delete_space`, only without entries and skills) |
| Create groups, manage logins, read the audit log | no | yes |
| See and manage spaces you do not administer | no | all team spaces |
| Read personal spaces | no | no |

A space admin only sees their own space(s) in the member tools. Spaces they do not administer are reported as "not found". The member tools (`space_members`, `space_add_member`, `space_remove_member`) are in everybody's tool list, in a short form for those who are no space admin; without the role a call is refused.

`space_members` also shows the **limits and the current usage** of the space (entries, bytes, skills, skill bytes and versions per skill, and for its collections the number of collections, records and their bytes, with the source of each limit). Limits are set by instance admins; if your space is about to run into one, ask for it to be raised.

## Members, roles and groups

### Who is in a space

*"Who is in the Support space?"* (`space_members`) lists every member (people and groups) with the role, and shows two settings: whether the space **requires approval**, and the **default role for everybody logged in** (if any). Someone can have access without being listed when the space is open to everybody logged in as a reader or author.

### Adding a member or changing a role

*"Add maria@example.com as author in the Support space."* (`space_add_member`)

- The person must have **logged in at least once** before you can add them. If Atrium says it does not know the user, ask them to connect an assistant first.
- The same command **changes a role**: add the person again with the new role.
- A tool that works on its own (a **service account**, Pro edition) is added by its address, `name@service.invalid`. It holds at most the curator role whatever you give it, is never an instance admin, and does not get the default role of your space: it reads and writes only where you gave it a role. Tokens are managed by instance admins ([Connecting other systems](../pro/service-accounts.md)). Entries that such a tool keeps up to date show `managed_by` and cannot be changed by people; archiving them stays possible.
- You can add a **group** instead of a person: *"Add the group 'support-team' as curator in Support."* A person gets the best of their own role, their groups' roles and the default role. Local groups are managed by instance admins; groups from your identity provider are not imported yet.
- A change takes effect immediately for new requests (the role cache is cleared on every membership change).
- Every change is recorded in the audit log with the person, the role and who made it.
- **The person is told by mail** if your instance admin switched notifications on: a mail marked *Access change* says that they were added, which role they now hold or that they were removed, who did it and what the role allows. Nobody else is told, and you are not told of your own change. An entry of a group is not announced.

### Removing a member

*"Remove maria@example.com from the Support space."* (`space_remove_member`, after your confirmation.) The person's entries stay, with their name as author. They lose access if they have no other role (for example through a group or a default role). Atrium does not prevent you from removing the last admin; an instance admin can always step in, but avoid it.

## Choosing roles

Give people the lowest role that lets them do their job:

| Role | Give it to | Notes |
|---|---|---|
| **Reader** | People who consume knowledge | Often covered by the default role |
| **Author** | People who document and maintain | Their entries are drafts when the space requires approval |
| **Curator** | Subject experts who review | Needed at least **twice**: curators cannot approve their own skill versions, and a second pair of eyes is the point of a review. Their own entries start as drafts in a space with approval |
| **Admin** | The one or two people who manage membership | They also review as curators |

Rules of thumb:

- **Two curators per space** with approval, so that review continues when one is away.
- **Do not make everybody a curator.** Review is a control; fewer, careful reviewers beat many hurried ones.
- **Prefer groups** over long lists of people, if your identity provider or the instance admins provide matching groups. Access then follows the group.
- **Authors review nothing, curators are not admins.** In a space with approval only admins save approved entries directly; the entries of curators start as drafts, which they release on purpose. An admin should not routinely approve their own work; Atrium lets admins do it to avoid deadlocks, and marks it in the audit log.
- Skills are a higher-trust content type: be more careful with who may publish them (curators) and who may unblock (you).

## Spaces below other spaces (Pro)

In the Pro edition an organisation can arrange its team spaces in a tree (company, department, team). Memberships then flow down: the **nearest entry wins**. A person's role in a space is the one from the space itself if they have an entry there, otherwise from the space above, and so on upwards. An entry of your own in a space overrides what the space above would give, so you can give somebody a lower role, or a higher one, in your space only. How it works, the rules and the limits are in [Atrium Pro](../pro/pro-edition.md#spaces-below-other-spaces).

What it means for you as a space admin:

- **`space_members` shows the entries of your space and, separately, what it takes over** (`inherited_members`, with `inherit_members` telling whether the inheritance is on). Somebody who has an entry of their own in your space is listed once, with that entry. The space an inherited role comes from is named only if you can see that space; otherwise it says "a space above". Instance admins also see where each comes from in the rights report.
- **An admin of a space above is admin in yours** as long as your space inherits, and reads its content. For a sensitive space ask for the inheritance to be switched off; then only the entries of your space count.
- **You can arrange your own space** (`admin_space_parent`, with your confirmation): switch the inheritance off, or take the space out of the tree. Switching it on again, and putting a space below another one, need the admin right in both spaces, because the members of the space above gain access. Think about who is affected before you confirm.
- **Entering a person only in your space** gives them access to it and nothing above. Removing an entry in your space does not necessarily end their access: they may inherit one from above.
- The default role of a space is not inherited; each space has its own.

## Lifting blocks and deleting

### Lifting a skill block

A curator blocks a skill version when it turns out to be harmful or wrong. Only **you or an instance admin** can lift the block (`unblock_skill`):

1. Find out why it was blocked: the reason is recorded. *"Show the blocked versions of support-reply."* (`list_skills` with `all_versions`).
2. Check that the problem is solved. Usually the right answer is *not* to unblock the old version but to have the author file a corrected version for review.
3. If you do unblock (*"Unblock version 2 of support-reply, reason: the wrong step was fixed in a review on …"*, after confirmation), the version becomes **approved**, not published. A curator releases it again (class C: an instance admin). The files are checked against their digest at that point.

A reason is required and goes to the audit log.

### Deleting entries for good

`delete_knowledge` removes an entry with its version history. It cannot be undone and is meant for cases like personal data that must not be kept, or content filed in the wrong place by mistake. In all other cases **archive** instead (`archive_knowledge`): nothing is lost and it can be restored. Deletion needs your confirmation. Curators cannot do it. It also works on archived entries, so archiving an entry first (to stop it being served at once) does not stand in the way of deleting it for good.

Deleting skills for good is for instance admins, because skills are instructions that assistants followed. Ask an instance admin if one must go; block or archive in the meantime.

## Taking a space's knowledge out

As admin of a space you can export everything in it as Markdown files (and its collections as JSON files), for a copy of your own, a migration or an archive. Ask: *"Export the Support space."* (`export_knowledge`). Without a space name, all team spaces you administer are exported together.

The assistant answers with a link that works for **ten minutes and only once**. You open it in your browser; there is nothing to install. The ZIP file holds a folder per space, one Markdown file per entry and an `index.md` that lists them. It follows the [Open Knowledge Format](https://github.com/GoogleCloudPlatform/open-knowledge-format) (OKF, version 0.2), so tools that read that format can use it; what only Atrium knows is under the key `atrium` in each header, including the references to the originals (`origins`) of an entry.

- **What is in it:** every entry of the space in every state: approved, draft, returned and archived, each with its title, type, tags, state, author, responsible person, review date and version in a header. The `status` field says whether the entry was approved (`stable`), still a draft (`draft`) or archived (`deprecated`); the exact state is under `atrium`.
- **Collections:** the collections of the space that you administer go along, archived ones included, each in a folder `collections/<name>/` with its records as a JSON file (exact values, with the ID of every record), `schema.json` and `manifest.json`; the `index.md` of the space lists them. A collection with members of its own where you are not admin (Pro) stays out. For a spreadsheet, export a collection on its own as CSV (see [Exporting records](#exporting-records)).
- **Relations:** the relations that start in the space (at its entries, or at the collections that go along and their records) are listed in `relations.json` of the space, with the type and both ends by kind and ID, as far as you may read both ends. A relation with an end in a personal space is never part of a team export.
- **What is not:** the history of earlier versions, handoffs and skills (export a skill with its own ZIP, see [Skills](../skills.md)), and personal spaces. Nobody can export someone else's personal space.
- **Who may:** admins of the space and instance admins. Curators, authors and readers cannot, and the assistant does not tell them whether the space exists.
- **Trace:** every export is in the audit log with the space, the number of entries and, if collections went along, their number and the number of records, never the content; each collection also has its own entry `collection_export`.
- **Treat the file like the space itself.** It contains drafts and archived entries that not every reader of the space could see. Keep it where only the right people can open it.

## Collections

A **collection** is a named set of records with typed fields that assistants query exactly: complete lists, counts and sums instead of the best search hits. Typical collections are partner profiles, an IT inventory, software licences, products, locations or suppliers, kept next to the entries that explain them. A collection is not a CRM, an ERP or an SQL console; it is the structured part of the space's knowledge. How people use collections is in the [everyday-use guide](01-user.md#collections-exact-lists-counts-and-sums), how authors fill them in the [author guide](02-author.md#writing-records-in-collections), and the full reference is [Collections](../collections.md).

As admin of a space you create its collections and decide their structure. In your personal space you are the admin as well, so everything here also applies to your own collections there.

### Rights

A collection belongs to exactly one space and takes its rights from there:

| | Reader | Author | Curator | Admin of the space |
|---|---|---|---|---|
| Find the collection, see its fields, query and aggregate its records | yes | yes | yes | yes |
| Add, change and delete records, import | no | yes¹ | yes¹ | yes |
| Create a collection, change its settings and fields, undo a migration, set indexes, export its records, archive, delete | no | no | no | yes |

¹ Not in a collection that only admins write (see [Who writes](#who-writes-authors-or-admins-only)).

- **Instance admins** count as admins of every team space and so of its collections. They never see a collection in a personal space.
- **In the Community edition a collection has exactly the members and roles of its space.** To give other people access to a collection than to its space, put it into a space of its own. The member tools refuse a collection and point to its space.
- **In the Pro edition** (feature `space_hierarchy`) a collection of a team space can have **members of its own**: *"Make paul@example.com author of the collection Salaries."* (`space_add_member` with the name of the collection). An entry in the collection counts instead of the role from the space, so a reader of the space can be author of one collection and somebody outside the space reader of it. An admin of the collection manages it and its own members without administering the space. You can also **close** a collection to the members of the space (`admin_space_parent` with `inherit_members=false`; it needs an admin of its own first, because you lose access as well unless you are a member of it). Details in [Atrium Pro](../pro/pro-edition.md#collections-with-members-of-their-own).
- **Who manages a collection** is decided by the admin role in the collection itself: as long as it takes over the members of the space, that is you.
- **Archiving** a collection hides it from everybody but its admins, who restore or delete it. **Archiving the space** hides its collections as well. The roles are checked on every call.

### Creating a collection

Describe what the collection is for and let your assistant propose the fields before it creates anything:

*"Create a collection 'partners' in the Sales space for our partner companies: partner number as the key, company name, country as ISO code, status (active, paused, ended), annual revenue in EUR (net, last full business year), account manager, industries as a list. Show me the schema first."* (`manage_collection` with `create`)

- **The description** becomes a document of its own that `search_knowledge` finds; the records are not part of the search. Write what the data means, where it comes from, how current and complete it is and what it leaves out: *"Partner master data from the contract files, kept by Sales Operations and updated monthly; revenue only for partners with a contract of at least one year."* Assistants read it to decide whether the collection answers a question and to say how far a number goes.
- **The slug** is the short name in the address, taken from the name unless you give one.
- **Who writes:** see below. You change name, description and this setting later with `update`.
- **Limits:** by default a team space holds up to 50 collections with 1,000,000 records and 1 GB together, and a record holds at most 256 KB. An instance admin can change the limits of your space.

### Designing the fields

A collection has at most 300 fields. Field names use `a-z`, `0-9` and `_` and start with a letter; `id`, `key`, `revision`, `extra`, `and`, `or`, `not` and the time stamp names (`created_at`, `created_by`, `updated_at`, `updated_by`) are reserved.

| Type | For | Notes |
|---|---|---|
| `text` | names, codes, notes | `max_length` (default 20,000 characters) |
| `integer` | whole numbers | up to 2⁵³ |
| `number` | amounts, measurements | exact decimal, up to 30 digits; sums and averages are exact |
| `date` | days, as `YYYY-MM-DD` | filters understand `today`, `today+90`, `today-30` |
| `boolean` | yes or no | |
| `choice` | one value of a fixed list (`choices`) | up to 500 values |
| `list` | several texts, such as industries or tags | up to 1,000 items |

Every field can have a `description` (what it means, for example *net revenue of the last full business year*), a `unit` (`EUR`, `kg`) and `required`. Hints for imports: `date_formats` (for example `DD.MM.YYYY`), `decimal_comma` (reads `1.234,56`), `list_separator` (default `;`) and `aliases` (other column names, for example `Firma` for `company_name`).

Good practice:

- **Descriptions and units are what the assistant reads** to pick the right field and to explain a number. Say the currency, net or gross, the period.
- **Make a field required only when it is always known.** A required field refuses every record without it, in imports too. Missing values are reported honestly anyway (`missing`).
- **Prefer `choice` to free text** for status and categories, so that counts per status work.
- **Amounts in several currencies:** Atrium does not convert. Add a currency field and say in the descriptions that sums must be grouped by it.
- **No nested objects.** The contact persons of a partner belong into a collection of their own, or into a text field; [relations](../relations.md) link the records. (With Atrium Pro, an [internal pipeline](../pro/knowledge-pipelines.md#internal-pipelines-collections-computed-from-collections) can join collections into a new one.)
- **No secrets.** Passwords, keys, tokens, card numbers and IBANs are refused in every value (see [IBAN fields](#iban-fields) for the one exception).

### Key, normalisation and compare fields

A **key** of up to three fields (text, integer, date or choice, all required) identifies a record: a write or an import with a key that exists changes that record instead of adding one. Before keys are compared they are normalised by the steps you choose per key field (`normalize`):

| Step | Effect |
|---|---|
| `trim` | white space at both ends removed, runs inside collapsed (always, when no step is given) |
| `case` | upper and lower case are the same |
| `unicode` | compatible Unicode forms are the same |
| `separators` | spaces, `-`, `.`, `/`, `_` are removed |
| `leading_zeros` | leading zeros of every run of digits are removed |

With `trim`, `case` and `separators`, *P-10042*, *p10042* and *P 10042* are the same partner. The value stays as it was written; the normalised key is unique, and the database enforces it.

**Without a key** a record is found only by its ID, and writes and imports only add records. Name up to five **compare fields** then, for example company name and city: a new record whose compare values are the same as those of an existing record (ignoring case, white space, Unicode forms and separators) is reported as a likely duplicate and saved only when the user confirms.

A key can be added later. It is a schema change like the others and is applied only when every record has a unique key.

### Who writes: authors or admins only

Records have no drafts and no review: what is written is visible to every reader at once. So that a space with mandatory approval keeps its rule, a new collection takes its setting from the space: **where approval is mandatory, only admins write records** (`admins_only`); elsewhere authors and curators do. You can change it either way:

- *"Let authors maintain the collection 'laptops'."* (`update` with `admins_only=false`), for example for an inventory in a space whose articles need approval;
- *"Only admins may write the collection 'partners'."* (`admins_only=true`), for master data that few people should change.

Everybody sees the setting in `list_collections` and `describe_collection` (`writes_by`). Each change is in the audit log.

### Source and supplier

Say where the records of a collection come from and how current they are, so that every answer can name it:

- *"The partners come from the CRM export of the sales team, as of 1 December."* (`source` with `source` and `as_of`). `describe_collection`, `list_collections` and every answer of `query_objects` show both; an empty value removes them.

When another system keeps a collection up to date through a **service account** (part of Atrium Pro, set up by an instance admin), name that account the collection's **supplier** (a [knowledge pipeline](../pro/knowledge-pipelines.md), which reads another database, does this by itself; to end it, delete the pipeline instead of detaching the supplier):

- *"From now on, partners-feed@service.invalid supplies the collection 'partners'."* (`supplier` with the address, after your confirmation). From then on only the supplier writes the records: nobody adds, changes, imports or deletes any by hand, you included, and `writes_by` says `supplier`. The account needs the role of an author in the collection (`space_add_member`). It sets `source` and `as_of` itself after each update.
- You keep the schema: fields, indexes, archiving and deleting stay with you. Tell the people who run the supplier before you change fields, because their mapping has to fit the new schema; a supplier stops rather than write into fields that changed.
- *"Detach the supplier of 'partners'."* (`supplier` with `remove=true`, after your confirmation) gives the records back to the people; updates from the source no longer arrive.

The lock covers the whole collection: data that partly comes from a source and partly from people belongs in two collections, linked with relations where needed. Relations of supplied records are linked as before, by those who would write the collection without a supplier.

### Filling a collection from another database (Pro)

In the Pro edition you can keep a collection up to date from a database of another system, for example the orders of the shop, with a **knowledge pipeline**. An instance admin first releases the connection to your space, with the tables you may use; then you do the rest in the chat:

- *"Which pipeline connections can we use?"* (`admin_pipeline_connections`) and *"Show me ten orders from shop."* to get to know the data.
- *"Create a pipeline from shop into the collection orders and update it every night."* (`admin_pipelines`) Your assistant proposes the query, a preview shows up to 20 rows, and you approve it. From then on only the pipeline writes the records.
- *"How is the pipeline Orders doing?"* You also run, pause and delete it yourself, and allow a large deletion that was held.

**Computed collections.** From collections you already have, whatever fills them, a pipeline can compute a new one and keep it up to date: *"Build a monthly statistic per product from orders and products, whenever one of them changes."* You need no release for this, but you must be admin of the result and of every source. If people could read the result but not the sources, Atrium names them and asks you first.

You see the pipelines of the collections you manage. What you bring in can be read by everybody who reads the collection, so take only the columns that are needed. An example from the release to the finished statistic: [the whole way](../pro/knowledge-pipelines.md#from-a-source-to-a-statistic-the-whole-way).

### Changing the schema

A schema change always sends the complete new field list: your assistant takes the current one from `describe_collection`, changes what you say and shows you the result. Atrium compares it with the current schema:

- **Widening** applies at once and touches no record: a new optional field, another choice, a field that is no longer required, `integer` to `number`, new descriptions, units and import hints.
- **Everything else migrates the records:** a changed type, a removed or renamed field, fewer choices, a new required field, a changed key or compare fields. Atrium first reports what would happen (a dry run): how many records change, which values move to extra, which come back from extra, and which records would not fit. It applies the change only after you confirmed (`confirm=true`), and only when every record fits. The migration runs in one transaction while writes wait. Every schema version is kept.

Say how values move:

| Instruction | You say | Stored as |
|---|---|---|
| `renames` | *"Rename firma to company_name."* | `{"firma": "company_name"}` |
| `value_maps` | *"Map Aktiv and A to active."* | `{"status": {"Aktiv": "active", "A": "active"}}`, applied before converting |
| `defaults` | *"Records without a country get DE."* | `{"country": "DE"}` |
| `from_extra` | *"Take the imported column Branche into the new field industry."* | `{"industry": "Branche"}` |

A value that cannot be converted goes to extra with the reason, and a removed field goes to extra as a whole: nothing is lost. If records would not fit (a new required field without a value, say), nothing changes; give a default or a value map, keep the field optional, or fix those records first.

**From unsorted data to a clean schema**, the usual way:

1. Create the collection with the fields you are sure of.
2. Have the spreadsheet imported. Unknown columns and values that do not fit go to extra, and the import check proposes fields for those columns (a type and, for few distinct values, the choices).
3. Look at what went to extra: `describe_collection` counts it per name.
4. *"Add the field industry as a choice of the proposed values and take the values over from the column Branche."* Read the dry run and confirm.

### Undoing a migration

*"Undo the last schema change of partners."* (`manage_collection` with `undo`) The last migration can be undone for 14 days, as long as no record was added, changed or deleted since and no other schema change followed. `describe_collection` tells you whether it is still possible (`undo_available`). A widening change touched no record and has nothing to undo; change the schema again instead.

### Making queries fast: indexes

**What an index is.** Think of the index at the back of a book. To find every page about a topic, you can leaf through the whole book, or look the topic up in the index and go straight to the right pages. A collection is the same. Without an index, a question like *"all partners with more than 100,000 EUR revenue"* or *"the 20 contracts that end first"* makes the database read every record, because it has to compare or sort a field (here: the revenue, the end date). With a few thousand records nobody notices. With tens of thousands or more, such a question takes seconds, and it gets slower as the collection grows. An **index on the field** keeps its values sorted, so these questions read only the records they need.

**What it changes, and what not.** An index changes no record and no answer, only the speed. It costs a little: some disk space and a little time on every write, because the index is kept up to date. So set one where it helps, not on every field. Questions for exact values (*"partners in France"*, *"status active"*) are fast without one. And an index helps only a question that needs few of the records: *"the contracts that end next month"* or *"the 20 largest partners"*, not *"the total revenue of all partners"*, which has to read every record anyway.

**When it pays off: Atrium tells you.** You do not have to guess. Atrium counts the questions that took longer than a second, or were stopped because they took too long, and that an index on a field would have made fast: because they sort by the field, or pick out at most one in ten records by it. Questions that read most records anyway are not counted, so Atrium does not suggest an index that would not help. Once a collection holds at least 10,000 records and the same field was slow at least five times in two weeks, your assistant tells you, in plain words: after such a slow question (*"This took 3 seconds because ..."*), when you look at the collection (*"Describe the collection partners."*), and in the list of your collections. People who do not manage the collection are told that an admin could make it faster. The numbers are set by your instance admin.

**Setting one.** *"Set an index on annual_revenue in partners."* (`manage_collection` with `index` and `field`) Your assistant explains first what it does and asks you. Atrium builds the index in the background, from seconds to a few minutes; everything keeps working meanwhile. *"Describe the collection partners."* shows its state (`building`, then `ready`), how often it was used and how big it is.

**Which fields can have one.** Numbers (`integer`, `number`), dates and choices. A text field only if its values are limited to 500 characters (`max_length`): longer texts do not fit into an index. Yes/no fields and lists cannot have one, and do not need it.

**Removing one.** *"Remove the index on annual_revenue in partners."* (`remove=true`) Answers stay the same; questions on that field get slower again. Atrium suggests removing an index that nobody has used for 30 days.

**Limits.** By default a collection can have up to 5 indexes, and the instance up to 100 together; your instance admin sets these numbers and can switch indexes off. An index follows its field through schema changes: a renamed field takes it along, a removed field loses it. While a text field has an index, its `max_length` cannot be raised above 500; remove the index first.

### Exporting records

You can take the records of a collection out as a file, for a spreadsheet, another program or a copy of your own: *"Export the collection partners as CSV for Excel."* (`export_objects`). The assistant answers with a link that works for **ten minutes and only once**, the file name and the number of records. You open the link in your browser; an assistant that can run commands (Claude Code, Codex) can also download the file for you. The file is made by Atrium when you open the link, so the records do not pass through the chat and nothing is cut off, however many there are.

- **All or some:** *"Export the active partners in France, only partner number, name and revenue, sorted by revenue."* The same filters, fields and order as a question work.
- **Excel with German settings:** ask for semicolons and decimal commas (*"as CSV for a German Excel"*): the file then opens in the right columns with `1234,5`. Without them the file uses commas and `1234.5`, as most other programs expect.
- **CSV or JSON:** CSV for spreadsheets, JSON (*"as JSON"*) for other programs, with every value exactly as stored. *"As a ZIP with the schema"* adds `schema.json` (the fields with their types, units and import hints) and `manifest.json` (what the file holds).
- **Formulas:** a text that starts with `=`, `+`, `-` or `@` would run as a formula in a spreadsheet. The CSV puts an apostrophe before such texts, so the spreadsheet only shows them. For other programs ask for the values unchanged (`raw`).
- **Values that did not fit** (extra) and the record IDs are left out unless you ask for them (*"with extra and the IDs"*).
- **A file you can import again:** a CSV of a collection imports into a collection with the same fields (see [the author guide](02-author.md#importing-a-csv-file)).
- **One state:** the file shows the collection as it was when the download began, even if colleagues write meanwhile.
- **Who may:** admins of the collection (and instance admins in team spaces); in your personal space you. Readers and authors cannot; they can still ask questions and get lists in the chat.
- **With the space:** the export of the whole space (see [Taking a space's knowledge out](#taking-a-spaces-knowledge-out)) takes every collection you administer along, as JSON with the schema.
- **Trace:** every download is in the audit log with the number of records, never values. Treat the file like the collection: keep it where only the right people can open it.

### Archiving and deleting a collection

- **Archive** (`archive`, *"Archive the collection laptops-2025."*): the collection disappears for everybody except those who manage it, and nobody queries or writes it any more. Its records stay, and `unarchive` brings it back. Archived collections are listed with *"Show the archived collections of Sales."*
- **Delete** (`delete`, after your confirmation): removes the collection and all its records for good. It cannot be undone. Use it for a collection created by mistake or data that must not be kept; archive in all other cases.
- Single records are deleted with `write_objects`, by you or by the authors; that is for good too.
- A team space that still holds a collection cannot be deleted. Moving a collection to another space is not possible yet.

### IBAN fields

Every value is checked like the text of an entry: passwords, keys, tokens, card numbers and IBANs are refused, in the fields and in extra. For the bank details of partners you can mark one text field as an **IBAN field** (`allow_iban`), but only when an instance admin has switched IBAN fields on for the instance (`collections.allow_iban_fields`, off by default). IBANs are then accepted in that field only; everywhere else, and card numbers and credentials anywhere, stay refused. The mark is a check of values, not a right: everybody who reads the collection reads the field. For bank details, consider a collection in a space of its own with few members.

### Personal data in collections

Collections often hold personal data, contact persons for example. The rules for entries apply: what an assistant reads goes to the provider of that assistant, and a collection is no place for special categories of personal data without a decision of your organisation. A query sends only the fields it selects and an aggregate only the sums. The descriptions are indexed for the search, the records are not. The audit log records who wrote, imported, exported or changed the schema of which collection, with counts, never values. An export is a file in the hands of a person: it leaves Atrium's rights behind. To remove personal data on request, delete the record or set the field to nothing (`write_objects`).

### Relations

Records, collections and entries can be linked with **relations**, so that an assistant answers *"What belongs to the partner P-10042?"* exactly: its contacts, its contracts, the entries that describe it ([Relations](../relations.md)). Plan them with the collections: a collection *contacts* whose records are `contact_of` a partner keeps each fact once, instead of a column with names that nobody keeps up to date.

- **Who links:** a relation starts at its source and needs the right to change it. Records are linked by those who write the collection, entries by their authors and the curators of the space, collections by their admins. **In a space with mandatory approval only the curators and admins link entries**, authors do not, because a relation has no draft; for records the setting `admins_only` of the collection decides, as for writing them. The target only needs to be readable for the person who links, also in another team space.
- **Who sees:** only people who may read both ends. A link from your space to a confidential collection elsewhere shows nothing of it to your members.
- **Removing:** whoever may link at one of the two ends may remove a relation, so you can remove wrong links that others set to your records and entries.
- **Lifecycle:** deleting a record, an entry or a collection removes its relations; archiving hides them until it is restored; a schema change keeps them.
- **Limits:** at most 500 relations start from one entry, record or collection, and 100 are added per call.
- Every change is in the audit log (`relation_add`, `relation_remove`) with the type and the kinds of the ends.

## Settings only instance admins change

Ask an instance admin when you need to:

- create a new space, rename it, change its description (the description appears in assistants' instructions, so keep it short and clear),
- raise or lower the **storage limits** of the space (`admin_quotas`, effective at once), including the number of collections, records and their bytes,
- switch **IBAN fields** on for the instance, so that you can mark a field of a collection for bank details,
- switch **approval** on or off for the space,
- set the **default role** for everybody logged in (reader or author) or remove it,
- archive or restore the space,
- create or change local groups (groups from your identity provider are not imported yet),
- see who looked at or changed something (audit log),
- publish a class C skill or delete a skill,
- unlock someone who cannot log in.

## Daily and periodic workflows

**Onboarding a new team member.**
1. They log in once with their assistant.
2. You add them (person or group) with the right role, usually reader or author.
3. Send them the [everyday-use guide](01-user.md) and, for authors, the [author guide](02-author.md).
4. Check with *"Who is in the Support space?"*.

**Changing someone's role.** Add them again with the new role. For promotion to curator, check that they know the review rules ([curator guide](03-curator.md)).

**When someone leaves the team.**
1. Hand over what they answer for: *"Which entries in Support is maria@example.com responsible for?"* (`list_knowledge` with `owner`). A curator or the author then changes the responsible person entry by entry (`update_knowledge` with `owner`); the Pro edition can hand them all on in one step ([Atrium Pro](../pro/pro-edition.md#handing-on-responsibilities-space-admin-instance-admin)).
2. Remove them from the space.
3. If they leave the organisation, an instance admin locks the account and decides about their personal space ([Offboarding](../offboarding.md)). Ask them to move team knowledge out of their personal space first. Locked people stay members (so that a reactivation restores everything) but have no rights; `space_members` and `space_contacts` mark them `former`. Entries that name them as responsible keep the name, marked `former`, until you reassign them.
4. Check that the space still has two **active** curators and an admin.

**Quarterly access review.**
1. *"Who is in each of my spaces?"* Compare with the current team.
2. Remove people who left or no longer need access, lower roles that are higher than needed.
3. Check that curators are active: do drafts and skill drafts wait too long? If so, add or replace curators.
4. Review group memberships with your instance admin.

**Settling a dispute about content.** If an author and a curator disagree, the space admin decides: have the curator return the draft with a clear note, or approve it yourself (admins may approve; the audit log marks self-approval of your own drafts).

**Handling an incident** (a skill or entry caused harm).
1. A curator blocks or archives the content; you confirm that it is done.
2. Tell the instance admins; they can read the audit log to see who loaded the skill and when.
3. Decide with the author and curators how to fix it, and who reviews the new version.
4. Only then unblock or accept the new version.

**Setting up a collection.**
1. Agree with the team what the collection is for, where the data comes from and who keeps it current.
2. Let the assistant draft the fields from a sample of the data: *"Here are ten rows of our licence list. Propose a schema for a collection 'licences' in IT, with a key, and show it to me."* Check the descriptions, units, the key and which fields are really required.
3. Decide who writes (`admins_only`) and create it.
4. Have the first data imported leniently, look at what went to extra, and add the fields it needs with `from_extra`.
5. Tell the team that it exists and what it answers; the description makes it findable.

**Acting on an index hint.**
1. Your assistant says that questions on a field of a collection are often slow, or *"Describe the collection partners."* shows a suggestion.
2. Ask whether the field is one people really filter by range or sort by (prices, dates, amounts usually are).
3. If so, set the index and check a few minutes later that it is `ready`. The next questions on that field are fast.
4. Now and then look at the indexes of large collections: one that is never used can go.

**Deleting data on request (data protection).** If someone asks for personal data to be removed from the space, find the entry, check it, and delete it for good (`delete_knowledge`). For a record in a collection, delete the record or empty the field (`write_objects`). Record the request in your own process; the audit log keeps the action and the title of the entry, not its content, so keep personal data out of titles.

## Troubleshooting

| Problem | What to try |
|---|---|
| "User unknown, they must log in once first" | Ask them to connect an assistant and log in, then add them again |
| The person still has access after removal | They have it through a group or the default role. Check `space_members` and the groups |
| "Not found" for a space you manage | Check the spelling or slug. You see only spaces you administer |
| You cannot change the approval setting | Only an instance admin can (`admin_update_space`) |
| A curator cannot approve their own draft | Only in a space without approval, where a draft is a request for a second look. Another curator, or you as admin, approves. In a space with approval a curator may release their own draft |
| Unblocking did not make the skill available | The version is *approved*, not published. A curator must publish it again |
| Role changes seem not to apply | They apply to the next request. Check `space_members`, and look for roles the person has through a group or the default role |
| A person has access but is not among the `members` (Pro) | The space sits below another one and inherits the entry from there: look under `inherited_members` in `space_members` |
| You try to add a member to a collection | A collection has the members and roles of its space. Add the person to the space, or put the collection into a space of its own |
| A schema change says that records would not fit | Nothing changed. Give `defaults` or `value_maps`, keep the field optional, or correct those records first |
| "IBAN fields are switched off on this instance" | Ask an instance admin to switch `collections.allow_iban_fields` on, or keep bank details out of the collection |
| "There is no migration to undo" or "records were added, changed or deleted since" | Undo works only for the last migration, within 14 days, while no record changed. Change the schema again instead |
| Questions on a large collection take seconds | Ask *"Describe the collection ..."*: if it suggests an index, set it. Without a suggestion the slow questions were few or the collection is small; an index would not help much |
| "this collection has 5 indexes, the most it may have" | Remove an index that is used little (`describe_collection` shows `uses`), or ask an instance admin to raise `collections.max_field_indexes` |
| "indexes on fields are switched off on this instance" | An instance admin decides; `collections.max_field_indexes` is 0 |
| An index has the state `failed` | The reason is next to it. Ask again to try again; if it fails again, tell an instance admin |
| A schema change says the field has an index | Keep `max_length` at 500 or less, or remove the index first and change the schema once it is gone |
| "Only the admins of a collection export it" | You are reader or author of the collection. Ask an admin of the collection (`space_contacts`) |
| An export link says "not valid or has expired" | It works once and for ten minutes, and not after a restart of the server. Ask for a new one |
| "the collection changed since the link was made" | A field of the export was renamed or removed in the meantime. Ask for a new link |
| "You hold 10 export links that were not used yet" | Use one of them, or wait ten minutes until they expire |
| "Too many collections" or "too many records" | The limit of the space is reached. Delete or archive what is no longer needed (archived collections still count), or ask an instance admin to raise it |

## FAQ

**I was just made space admin, but the assistant says it cannot manage members.** Your assistant may still hold an older tool list. Reload the tools of the Atrium connector in your assistant's settings (Claude and ChatGPT both have a function for it; you do not need to reconnect) and open a new chat; if that does not help, restart the app. The role is checked on every call, so the change takes effect as soon as the assistant uses the full definition.

**Can I see what is in someone's personal space?** No. Nobody can, not even instance admins.

**Can I export my space?** Yes, as admin: *"Export the Support space."* You get a ten-minute, single-use link to a ZIP of Markdown files, drafts and archived entries included.

**Can I turn on approval for my space?** No, ask an instance admin.

**What is the difference between archive and delete?** Archive hides and keeps (restorable). Delete removes for good with the version history.

**Can I add a person who has never logged in?** No. They must log in once.

**What if I am the only admin and I leave?** Hand the role to someone else first. If you forget, an instance admin can still manage the space.

**Do role changes apply to open chats?** Yes. The assistant's next call uses the new role.

**Do I get a report on my space?** Yes, if the instance admin switched the daily report on: once a day a mail with the figures of the last 24 hours for each space you administer (new, changed, archived and deleted entries and skills, what waits for review, decisions, members that were added or removed, spaces that are nearly full). It holds counts only, no titles and no names, and it is not sent on a day with nothing to report.

**Is the person told that their role changed?** Yes, by mail, if the instance admin switched notifications on (see the guide for instance admins). The mail says what changed and who did it; it never contains content. Without notifications, tell them yourself.

**Can I lock a user out of Atrium?** Only for your space (remove them). Locking an account entirely is for instance admins.

**Who can see who is in my space?** Space admins and instance admins see the member list; members see the curators and admins through `space_contacts`.

**Can I give somebody access to my space without giving them the spaces above?** Yes: add them in your space only. They see it, and nothing above it. (Spaces in a tree are a Pro feature; without it every space has its own members anyway.)

**Can I keep one person of the space above out of my space?** Not by name. Switch the inheritance off for your space and add the people who belong there. See [Atrium Pro](../pro/pro-edition.md#spaces-below-other-spaces).

**Can a group be admin?** Yes, but prefer named people for admin and curator so that responsibility is clear.

**Can a collection have other members than its space?** Not in the Community edition: there a collection has exactly the members and roles of its space, so to show a collection to other people, put it into a space of its own. In the Pro edition (feature `space_hierarchy`) it can have members of its own and be closed to the space, see [Atrium Pro](../pro/pro-edition.md#collections-with-members-of-their-own).

**Can I restrict a field or some records to a few people?** No. There are no rights per field or per record; everybody who reads the collection reads all of it. Keep sensitive data in a collection of a space with few members, or, in the Pro edition, in a collection closed to its space.

**Can a schema change lose data?** No. Values that cannot be converted and removed fields go to extra with the reason, a migration needs your confirmation after a dry run, and the last one can be undone for 14 days while no record changed.

**Can I export a collection?** Yes, as its admin: *"Export the collection partners as CSV."* You get a ten-minute, single-use link to a CSV, JSON or ZIP file with all records or those you choose. The export of the whole space takes your collections along too, as JSON. See [Exporting records](#exporting-records).

**Can I keep a collection in sync with our CRM?** In the Pro edition from its database, see [Filling a collection from another database](#filling-a-collection-from-another-database-pro). In the Community edition data comes in by hand, through the chat or from a file. Nothing is written back into the CRM; data goes out as an export.

**What is an index, in one sentence?** A sorted list of one field's values, like the index of a book, so that questions that compare or sort that field do not have to read every record.

**Should I put an index on every field?** No. Each one costs disk space and slows writing a little. Set one where Atrium suggests it, or where you know people often ask for ranges or the top or bottom of a list.

**Can an index break something or change answers?** No. It changes only the speed. Building and removing it happen in the background while everything keeps working.

**Why did I not get a hint for my small collection?** Below 10,000 records (the default) a query is fast enough without an index, so Atrium does not suggest one. You can still set one.

**Why can authors not write in my new collection?** In a space where approval is mandatory, a new collection is written by admins only. Open it to authors with `admins_only=false` if that is what you want.

**Why can I not change a record although I am admin of the collection?** It is supplied (`writes_by: supplier`): its records come from another system and are changed there. If the collection should be maintained by hand from now on, detach the supplier.

**Why may the authors of my space not link entries?** In a space with mandatory approval only curators and admins link entries, because a relation takes effect at once and has no draft to review; they are the ones who approve. Authors still link the records of collections they may write.

**Do relations of my space go into the export?** Yes. `relations.json` in the folder of the space lists the relations that start there, as far as you may read both ends.
