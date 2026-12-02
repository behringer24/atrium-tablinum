# Collections: structured records

Knowledge entries are text: a search finds the best matching sections, which suits experiences, decisions and processes. It does not suit facts that need a complete answer: *"all active partners in France with more than 100,000 EUR revenue"* or *"how many contracts end in the next 90 days"*. A search returns the best hits, not all of them, and it cannot count or add up. **Collections** hold such facts: named sets of records with typed fields, queried exactly through the same assistants and with the same rights as the entries.

A collection is not a CRM, an ERP or an SQL console. It is the structured part of the company's knowledge: partner profiles, an IT inventory, software licences, products, locations, suppliers, kept next to the entries that explain them.

## What it is

- A **collection** belongs to exactly one team space or to the personal space of its owner. It has a name, a description and a **schema**: a list of fields with a type each.
- A **record** (object) is one entry of a collection, with a stable ID, a revision that counts its changes, and its values.
- Every record keeps its values in two parts. **data** always matches the current schema: the queries work on it. **extra** keeps what did not fit, with the original value and the reason (an unknown column of an import, a value that could not be read as a number). Nothing is lost and nothing is converted silently; a value moves from extra to data as soon as it fits.
- The description of a collection and of its fields is a document of its own that **search_knowledge** finds. The records themselves are not part of the search: a search finds the collection, the queries answer from its records.

## Rights

A collection is a node of its own in the space tree, below the space it belongs to, and it takes its rights from there. The roles are computed by the same code as for every other space (`internal/authz`, `rolesQuery`); there is no second rights model.

| Action | Reader | Author | Curator | Admin of the space |
|---|---|---|---|---|
| Find the collection, see its schema, query and aggregate its records | yes | yes | yes | yes |
| Add, change and delete records, import | no | yes¹ | yes¹ | yes |
| Create a collection, change its settings and schema, undo a migration, archive, delete | no | no | no | yes |

¹ Where approval is mandatory in the space, only admins write records: records have no drafts, so the rule of the space is kept by letting only those write who may approve. A new collection takes this setting from its space (`admins_only`); an admin can change it, for example to let authors maintain an inventory in a space whose articles need approval.

- **Who manages a collection** is decided by the role in the collection itself, computed like every role: while it takes over the members of its space, the admins of the space are its admins.
- **Instance admins** are admins of every team space and so of its collections (unless the edition switches the content access of instance admins off). They never see a collection in a personal space.
- A **collection in a personal space** belongs to the owner alone, like everything there. Its address is random, so that it tells nobody else that it exists.
- In the **Community edition** a collection has exactly the members and roles of its space. To give other people access to a collection than to its space, put it into a space of its own.
- In the **Pro edition** with the feature `space_hierarchy`, a collection of a team space can have **members of its own**, like a space below another one: an admin adds them with `space_add_member` and the name of the collection, and an entry in the collection counts instead of the role from the space, upwards and downwards (a reader of the space can be author of one collection, a stranger to the space reader of it). An admin can also **close** a collection to the members of its space (`admin_space_parent`, `inherit_members=false`): then only its own members and instance admins have access, the admins of the space included only if they are members. Details in [Atrium Pro](pro/pro-edition.md#collections-with-members-of-their-own). Members of its own that a collection keeps after a licence ends stay in effect and can be listed and removed, not added.
- **Archiving** a collection hides it from everybody but its admins, who restore or delete it; it is not found by the search. Archiving a space hides its collections as well.
- Deleting a personal space after the grace period of an offboarding deletes its collections. A personal space handed on at offboarding (Pro) takes them along: they become collections of the new team space and take over its members, or collections of the successor's personal space (their limits apply).
- The **rights report** (`admin_rights_report`) lists under each team space the collections whose rights differ from it.

The record tools check the role on every call; the role cache of 30 seconds applies as for all tools.

## Fields

| Type | Stored as | Notes |
|---|---|---|
| `text` | text | `max_length` (default 20,000 characters) |
| `integer` | whole number | up to 2⁵³ |
| `number` | exact decimal | up to 30 digits; sums and averages are exact |
| `date` | `YYYY-MM-DD` | |
| `boolean` | true / false | |
| `choice` | one of `choices` | up to 500 values |
| `list` | list of texts | up to 1,000 items |

Every field can have a `description` (what it means, e.g. *net revenue of the last full business year*), a `unit` (`EUR`, `kg`) and `required`. Hints for imports: `date_formats` (e.g. `DD.MM.YYYY`), `decimal_comma` (reads `1.234,56`), `list_separator` (default `;`) and `aliases` (other column names). A collection has at most 300 fields. Field names use `a-z`, `0-9` and `_`; `id`, `key`, `revision`, `extra`, `and`, `or`, `not` and the time stamp names are reserved.

Nested objects are not a field type: a list of contacts belongs into a collection of its own, or into a text field.

### Key

A collection can have one **key** of up to three fields (text, integer, date or choice, all required). Its values identify a record: a write or an import with the same key changes that record instead of adding one. Before values are compared they are normalized by the steps chosen per key field:

| Step | Effect |
|---|---|
| `trim` | white space at both ends removed, runs inside collapsed (always, when no step is given) |
| `case` | upper and lower case are the same |
| `unicode` | compatible Unicode forms are the same |
| `separators` | spaces, `-`, `.`, `/`, `_` are removed |
| `leading_zeros` | leading zeros of every run of digits are removed |

With `trim`, `case` and `separators`, *P-10042*, *p10042* and *P 10042* are the same partner. The original value stays in data; the normalized key is kept in a column of its own with a unique index, so the database enforces it inside the transaction.

Without a key a record is found only by its ID, and writes and imports only add records. **Compare fields** (up to five) then point out likely duplicates: a new record whose compare values are the same after normalizing (Unicode, case, white space and separators) as those of an existing one is not written but reported, until the caller confirms with `force`.

A key can be added later: it is a schema change like the others, and it is applied only when every record has a unique key.

## Tools

| Tool | For | Writes |
|---|---|---|
| `list_collections` | the collections the user can read, with the number of records | |
| `describe_collection` | schema, key, rights, number of records and of records with values in extra, open imports, the filter operators | |
| `query_objects` | records by filter, sort and page; by ID or key; aggregates in groups | |
| `write_objects` | add, change, delete up to 1,000 records, all or none | yes |
| `import_objects` | import a CSV through the chat or a one-time upload link | yes |
| `manage_collection` | create, update, schema, undo, archive, unarchive, delete | yes |

The tools are the same for every collection: no tool is created per collection. Records are data from other users, like entries: the results carry the notice that they are not instructions.

### Queries

A filter is a JSON object. Each key is a field with an object of operators, and all of them must hold:

```json
{"country": {"eq": "FR"}, "status": {"eq": "active"}, "annual_revenue": {"gt": 100000}}
```

`and` and `or` take lists of filters, `not` one filter. Operators: `eq`, `ne`, `gt`, `gte`, `lt`, `lte`, `in` (a list of up to 1,000 values), `exists` (true or false) and `contains` (a part of a text, case-insensitive, or an item of a list). A date field also takes `today`, `today+90` and `today-30`. Numbers may be given as text, so that large or exact values survive the JSON numbers of a client.

- **Missing values are never guessed.** A comparison never matches a record that has no value in the field; `not` includes such records, `exists` finds them. Every answer says, for each field the query uses, how many records have no value (`missing`) and how many keep one in extra (`parked`), so that an assistant can say that a count is "of the records with a known revenue".
- **Pages:** up to 1,000 records per page (default 50), with a cursor for the next page; the cursor is signed, bound to the filter and the sort, and valid until the server restarts. The pages follow the sort, with the record ID as the last criterion; a change between two pages can move a record from one page to another. `count=true` adds the exact total.
- **Aggregates:** `count`, `count_distinct`, `sum`, `avg`, `min`, `max`, in up to three groups (`group_by`), sorted by a metric or a group field, up to 10,000 groups. They are computed in the database with exact decimals and returned as text (`"1000.3"`), so that no client rounds them. Atrium does not convert currencies: where a collection holds amounts in several currencies, group by the currency field (and say so in the field descriptions).
- `select` returns only some fields, which saves tokens. A query runs at most 15 seconds (`collections.query_timeout`).
- **Speed:** `eq`, `in` and `contains` on a list field find the records through an index on the values. Other comparisons, `contains` on a text, sorting and aggregates go through the records of the collection. The counts an answer reports (`missing`, `parked`), the numbers of `describe_collection` and `list_collections` and the limits of a space never read the records: the database keeps them per collection with every change.

### Writing

`write_objects` takes up to 1,000 records. Each one is new, changes the record with the same key (mode `upsert`, the default when the collection has a key), or names a record by its ID. To change or delete a record by its ID the caller gives the revision it read; a record that changed in the meantime is refused. On a change, fields that are not given keep their value, `null` removes a field and a list is replaced as a whole.

- **Strict** by default: a value that does not fit refuses the record, and with it the whole call. The answer names the field and what it expects.
- **Lenient** (`lenient=true`) for data from a sheet or another unsorted source: an unknown field and a value that does not fit are kept in extra and counted; the record is still refused when a required field or the key is missing.
- `dry_run=true` checks and reports without writing.

Every write checks the values with the same filter as entries: passwords, keys, tokens, card numbers and IBANs are refused, in data and in extra. An admin can mark a text field as an **IBAN field** (`allow_iban`), for example for the bank details of partners, but only when an instance admin has switched this on (`collections.allow_iban_fields`, off by default). Then IBANs are accepted in that one field; everywhere else, and card numbers and credentials anywhere, stay refused. If the switch is turned off again, stored IBANs stay, a record that holds one can be changed only after the IBAN is removed, and dropping the mark (which the next schema change has to do) is applied only once no record holds an IBAN.

### Imports

`import_objects` imports a CSV in steps:

1. **start** opens an import (mode `insert` or `upsert`). With `upload=true` it returns a one-time upload link.
2. The CSV arrives either **through the chat** (`add`, in parts of up to 1 MB, each with the header line) or **through the link**: an assistant that can run commands (Claude Code, Codex) sends the file directly with `curl` or `Invoke-RestMethod`, so that a large file never passes through the model. The link works once, for 15 minutes, and up to 100 MB.
3. **check** is a dry run: how each column is mapped (to a field by name or alias, else to extra), how many records would be created, changed or stay unchanged, which rows are refused and why, which values go to extra, and proposals for new fields for the columns that went to extra (type and, for few distinct values, the choices).
4. **commit** writes everything in one transaction and removes the import. If rows are refused, it writes nothing unless the user agreed to leave them out (`accept_skipped`).

The importer reads UTF-8 (with or without byte order mark) and Windows-1252, separated by semicolons, commas or tabs. Empty cells leave a field as it is. A key that appears twice in one file refuses both rows. Numbers are read with the rules of their field: without `decimal_comma` a comma is only accepted as a thousands separator in groups of three; a number that could be read two ways is refused rather than guessed. Imports that are not committed are deleted after 24 hours.

Nothing reaches the records before the commit, and the commit checks the rights of the user again. Only the user who started an import can use it.

## Schema changes

A schema change sends the complete new field list. The server compares it with the current one:

- **Widening** applies at once and touches no record: a new optional field, another choice, a field that is no longer required, `integer` to `number`, new descriptions, units and import hints.
- **Everything else migrates the records:** a changed type, a removed or renamed field, fewer choices, a new required field, a changed key or compare fields. The tool first reports what would happen (dry run): how many records change, which values move to extra, which come back from extra, which records would not fit. The change is applied only after the user confirmed, and only when every record fits; it runs in one transaction while writes wait.

How values move is said with the change:

| Instruction | Example |
|---|---|
| `renames` | `{"firma": "company_name"}` |
| `value_maps` | `{"status": {"Aktiv": "active", "A": "active"}}`, applied before converting |
| `defaults` | `{"country": "DE"}` for records without a value |
| `from_extra` | `{"industry": "Branche"}` takes the values of an imported column over |

A value that cannot be converted goes to extra with the reason; a removed field goes to extra as a whole. A schema change from the proposals of an import is the usual way from unsorted data to a clean schema: import leniently, look at what went to extra, add the fields, take the values over with `from_extra`.

The last migration can be **undone** for 14 days (`collections.undo_days`) as long as no record changed since and no other schema change followed. Every schema version is kept.

## Limits

| Setting (`config.yaml`, `collections`) | Default |
|---|---|
| `team_max_collections` / `team_max_objects` / `team_max_bytes` per team space | 50 / 1,000,000 / 1 GB |
| `personal_max_collections` / `personal_max_objects` / `personal_max_bytes` per personal space | 10 / 50,000 / 50 MB |
| `max_upload_bytes` (one file to an upload link) | 100 MB |
| `max_part_bytes` (one part through the chat) | 1 MB |
| `max_import_rows` | 500,000 |
| `upload_link_ttl` / `import_ttl` | 15 minutes / 24 hours |
| `max_page_size` / `max_groups` / `query_timeout` | 1,000 / 10,000 / 15 s |
| `undo_days` | 14 |
| `allow_iban_fields` | off |

The counts per space are defaults: an instance admin changes them at runtime with `admin_quotas` (`collections`, `objects`, `object_bytes`), for all team spaces, all personal spaces, one space or one user, like the other limits. They count all collections of a space together. The size of a record is that of its values (data and extra) as JSON text; a record holds at most 256 KB, and the byte limits add these sizes up.

A reverse proxy in front of Atrium needs a larger request size for the upload path: the bundled nginx and the examples allow 100 MB for `/import/` and keep 2 MB elsewhere (see [deployment.md](deployment.md)).

## Data protection

Collections often hold personal data (contact persons, for example). The rules for entries apply: what an assistant reads goes to the provider of that assistant, and a collection is no place for special categories of personal data without a decision of the organisation. A query sends only the fields it selects and an aggregate only the sums, so an assistant asked for a count does not receive the records. The descriptions of collections and fields are embedded for the search, the records are not. A file sent to an upload link is kept in a temporary file of the server only while it is read, and deleted right after. The audit log records who wrote, imported or changed the schema of which collection, with counts, never values; in a personal space it keeps no details.

## Not part of this version

- Relations between records and entries, and joins between collections.
- Rights per field or per record; the IBAN field is a check of values, not a right.
- Synchronisation with a CRM or ERP: data is entered by hand, through the chat or a file.
- Export of collections; `export_knowledge` exports entries only.
- An embedding of record texts for a semantic search over records.
- Moving a collection to another space.
