# Relations: what belongs to what

A search finds what is similar. It cannot answer exactly which contacts and contracts belong to a customer, which entries describe a record, or which records a decision rests on. **Relations** answer that: typed, directed links between knowledge entries, records of [collections](collections.md) and collections, set by people through their assistant and read from both ends.

A relation is a fact someone stated, not a guess: an assistant lists it and reads both ends before it relies on it. Relations carry no rights. Whoever may read one end does not get to read the other, and a relation to something the reader may not see does not exist for them.

## What it is

- A **relation** starts at a **source**, has a **type** and ends at a **target**. It has a stable ID, an optional note of up to 500 characters, and remembers who added it and when.
- An **end** is a knowledge **entry**, a **record** of a collection or a **collection**. Every combination is allowed: record to record (also between collections), entry to record, entry to entry, entry to collection. Skills and handoffs are no ends.
- Ends are named by their internal ID, never by title, slug or the value of a key, so a relation survives renaming an entry, changing the schema of a collection and changing the key values of a record.
- A relation is stored once. The other direction is read from the same relation: listed from the target, it reads with the inverse label.

## Types

The types are a fixed list, the same in every instance, so that every assistant means the same by them.

| Type | Read from the source | Read from the target | Use it when |
|---|---|---|---|
| `belongs_to` | belongs to | has | the source is a part or a member of the target (a contact of a customer, a device of a location) |
| `contact_of` | is contact of | has contact | the source is a person to talk to about the target |
| `contract_of` | is contract of | has contract | the source is a contract or an agreement about the target |
| `describes` | describes | is described by | the source (usually an entry) explains, documents or assesses the target |
| `evidence_for` | is evidence for | is backed by | the source supports a statement or a decision in the target |
| `related_to` | is related to | is related to | the two belong together without a direction; use a more exact type where one fits |
| `derived_from` | is derived from | was summarised in | the source is a summary of the target, which it replaced; **written by Atrium only** |

`related_to` has no direction: adding it the other way round finds the relation that is already there.

`derived_from` is written by Atrium when an entry is stored with `replaces` (see [Summarising entries](#summarising-entries)); `manage_relations` neither adds nor removes it. Its note reads *Summarised in "title of the summary"*.

## Rights

**Seeing a relation** needs the right to read **both** ends in their current state:

- an entry the user may see: approved, or a draft of their own or in a space they curate; never an archived or expired entry, never one in an archived space;
- a record or a collection the user may read, as long as the collection is not archived.

The one exception is the target of a `derived_from` relation: an archived entry that a summary replaced is shown, from the summary, to those who may restore it (its author and the curators of its space), so that the trace of a summary does not vanish with the archive. Everybody else sees nothing of it.

A relation with an end the user cannot see is not listed, not counted and not named in an error. When the user loses access to a space, its relations disappear from their view; when they get it back, the relations are there again.

**Adding a relation** needs the right to link at the source and the right to read the target:

| Source | Who links it |
|---|---|
| Entry | curators of its space, and its author with at least the author role (the right to change it); in a team space with mandatory approval only its curators and admins |
| Record | whoever may write records of its collection (authors, or only admins where the collection says so; in spaces with mandatory approval that is the default) |
| Collection | its admins |

- **Personal spaces:** a relation may start in the user's personal space and point to team content they can read, for example their own note that describes a customer record. Only the owner sees it, because only they read both ends; colleagues never learn that it exists. A relation never points into a personal space from outside: when the target lies in a personal space, the source must lie in the same one. For the undirected `related_to`, name the personal end as the source.
- **Removing a relation** needs the right to link at one of its two ends, so that the people responsible for a record can remove a wrong link to it that someone else set. Like every action on a relation, it needs both ends to be visible.
- **Instance admins** are admins of every team space (unless the edition switches the content access of instance admins off) and link there like other admins. They never see a personal space.

The rules are checked by the store (`internal/relations`) on every call, not by the tools, and again inside the transaction that writes.

## Tools

| Tool | For | Writes |
|---|---|---|
| `list_relations` | the relations of one entry, record or collection, in both directions or one (`direction=out`, `in`), of one `type`, a page at a time (`limit` default 50, at most 200, `cursor`) | |
| `manage_relations` | `action=add` with up to 100 `links`; `action=remove` with `ids` or `links`, all or none | yes |

`get_knowledge` and `query_objects` carry the relations of what they return when `include_relations=true` is passed: up to 10 per entry or record (`relations_more` says that `list_relations` has further ones), in the same form and under the same rights as `list_relations`, so that the assistant needs no second call. For `query_objects` this works for results of at most 20 records; with more, it says so and the assistant passes a smaller `limit`. Without the switch nothing changes.

An end is given as `{"kind": "entry", "id": "…"}`, `{"kind": "record", "id": "…"}`, `{"kind": "record", "collection": "business-partners", "key": {"partner_id": "P-10042"}}` or `{"kind": "collection", "collection": "business-partners"}`. Every relation in an answer names the other end with its kind, ID, title (for a record the values of its key) and space, so that the assistant reads it with `get_knowledge` or `query_objects` by ID or key.

- Adding a relation that already exists changes nothing and reports it under `existing`, so adding is safe to repeat.
- Notes are checked for secrets like every text, and they are data from other users: the answers carry the notice that they are not instructions.
- A list goes one step: the relations of one end. Paths over several steps are left to the assistant, which lists the next end.

A typical use: *"Prepare me for the meeting with Alpha GmbH."* The assistant finds the customer record with `query_objects`, lists its relations, reads the contacts and contracts linked to it by their keys and the entries that describe it with `get_knowledge`, and searches the general sales guidelines separately with `search_knowledge`. It names what is linked and does not invent what is not.

## Lifecycle

- **Deleting** an entry, a record or a collection removes its relations in the same transaction, whatever deletes it (a tool, the deletion of a space, an offboarding); deleting a collection removes the relations of all its records. No relation points to nothing.
- **Archiving** an entry or a collection takes its relations out of sight; restoring it brings them back.
- **Moving** an entry to another space keeps its relations; who sees them follows the new space. The personal rule applies when a relation is written, the visibility always.
- **Schema changes and migrations** of a collection keep the IDs of its records and so their relations.

## Export

`export_knowledge` writes `relations.json` into the folder of every exported space in which relations start: those from its entries, and from the collections it takes along (the ones the user manages) and their records. A relation is part of it only when the user sees both ends; a relation with an end in a personal space is part only of the export of that personal space. The file names the ends by kind and ID (and the slug of the collection for records and collections), never by title:

```json
{
  "format": "atrium-relations",
  "version": 1,
  "space": "sales",
  "relations": [
    {"id": "…", "type": "contact_of",
     "source": {"kind": "record", "id": "…", "collection": "contacts"},
     "target": {"kind": "record", "id": "…", "collection": "business-partners"},
     "note": "Main contact since 2025", "created_at": "2026-12-06T10:00:00Z"}
  ]
}
```

The index of the space names the file and the number of relations; the audit entry `knowledge_export` counts them.

## Limits

| Limit | Value |
|---|---|
| Relations per call of `manage_relations` | 100 |
| Relations that start from one entry, record or collection | 500 |
| Length of a note | 500 characters |
| Relations per page of `list_relations` | 50 by default, at most 200 |

The limits are fixed. They keep a single end from becoming a list that no assistant can read in one go.

## Audit

Every change is recorded: `relation_add` and `relation_remove`, with the ID of the relation, its type and the kinds of both ends. An event is recorded for the space whose right allowed the change (for adding the source), and it names only the end in that space by ID: the readers of that log may not see the other end. In a personal space the log keeps no details, as everywhere.

## Not part of this version

- Relations as part of the answers of `get_knowledge` and `query_objects`; the assistant asks `list_relations`.
- Paths over several steps, joins between collections and searches by relation.
- Types of an organisation's own, and a type catalogue per collection.
- Relations to a particular version of an entry; a relation always means the entry as it is now.
- Importing relations from a file.

## Summarising entries

`store_knowledge` with `replaces` turns a new entry into the summary of existing ones: `replaces` lists up to 20 approved entries **of the same space** (replacing across spaces is not supported), and the sources are archived together with saving the summary, in one transaction. Archived entries are kept and can be restored; each source gets a `derived_from` relation from the summary.

1. The first call stores nothing and lists the entries (`result: replace_confirm_needed`). The assistant shows them to the user, who confirms that they are summed up completely.
2. The second call with `confirm_replace=true` stores the summary. It is not stopped by a duplicate warning for its own sources.
3. **Whoever may not archive all the sources** (an author who replaces entries of a colleague, or anybody in a space with mandatory approval) stores the summary as a **draft**. The sources stay approved until a curator approves the draft (`review_knowledge`, whose confirmation names the entries); then they are archived. A source that was changed or archived in the meantime is left alone.
4. Entries that a tool keeps up to date (a Git sync) cannot be replaced. Moving a draft summary into another space drops the pending replacement.
5. The audit log records the `store` with the number of sources and an `archive` for each source with the ID of the summary (`replaced_by`).
