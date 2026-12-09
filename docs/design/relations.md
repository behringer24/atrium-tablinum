# Relations

**Status:** built (see the [changelog](../../CHANGELOG.md) and the reference [Relations](../relations.md)). This note records the decisions and their reasons. The decisions taken as defaults when the feature was built were reviewed on 2026-12-06: most were confirmed, two changed (personal spaces and spaces with mandatory approval).

Collections hold facts, entries hold experience and decisions, and a search finds what is similar. What was missing is the exact connection: which contacts and contracts belong to a customer, which entries describe a record. Without it an assistant guesses by similarity, or the same fact is copied into an article so that the search finds it. Relations are the third part: *use semantic search to discover, structured queries to verify, relations to connect*.

## Principles

- **A relation is a fact someone stated.** It is set by a person through their assistant, never derived from a search or an embedding. An assistant reads both ends before it relies on a relation and does not claim one that is not listed.
- **No rights through relations.** A relation never opens an end. It is visible only to those who read both ends, in their current state, so that it cannot reveal a draft, an archived entry, a closed collection or a personal space, neither by a title nor by an ID, a count, the order of a list or an error.
- **One step.** `list_relations` lists the relations of one end. Traversals over several steps, joins and searches by relation come only with concrete use cases.
- **PostgreSQL is enough.** One table, two indexes, no graph database.

## Decisions

### Model

- One table `relations`: `source_kind`/`source_id`, `type`, `target_kind`/`target_id`, `note`, `created_by`, `created_at`. The kinds are `entry`, `record` and `collection`. A relation is stored once; the reverse direction is read from the same row through the index on the target.
- **No foreign keys.** An end lives in one of three tables. Instead, statement-level triggers on `documents`, `collection_objects` and `collections` remove the relations of deleted ends in the same transaction, so that no code path (a tool, the deletion of a space, an offboarding, a cascade) can leave a relation that points to nothing. Adding locks the rows of both ends until it commits, so an end cannot be deleted between the check and the insert.
- **Internal IDs only.** Titles, slugs, key values and search hits change; IDs do not. The tools accept a collection's slug and a record's key for convenience and resolve them to IDs before anything is written.
- **Unique per source, type and target.** Adding an existing relation reports it as existing instead of failing, so that an assistant can repeat a call safely. For the symmetric type the other direction counts as the same relation.
- **No self-links.** A relation needs two different ends.

### Type catalogue

- A **fixed list** in the code (`internal/relations/types.go`): `belongs_to`, `contact_of`, `contract_of`, `describes`, `evidence_for`, `related_to`, each with a label and an inverse label, `related_to` symmetric. *Confirmed 2026-12-06.* A fixed list means the same in every instance and every assistant; types of an organisation's own can follow when the need is clear.
- Every type is allowed between every pair of kinds. Limiting types to kinds (only entries `describe`) would refuse uses nobody foresaw and protects nothing.
- `derived_from` (an entry that summarises and replaces others) is a type written by the server, not by users: `store_knowledge` with `replaces` writes it, `manage_relations` refuses to add or remove it. *Confirmed 2026-12-06, built 2026-12-09.* The archived source stays visible as the target of this relation, from the summary, to those who may restore it; otherwise the archive would hide the very trace a summary leaves. Only entries of the same space can be replaced.

### Rights

- **Seeing** needs the read right on both ends in their current state (entries through the one visibility predicate of `internal/visibility`; records and collections through the collection store; archived ends are invisible, also to the admins who can restore them).
- **Adding** needs the right to link at the source and the read right at the target. The right to link is the right to change the end: for an entry that of changing it (curators, or its author with the author role), for a record the right to write records of its collection, for a collection that of managing it. *Confirmed 2026-12-06.* Team spaces may be linked across with these rules: the link lives with its source, and whoever reads the target already knows it exists.
- **Spaces with mandatory approval:** only curators and admins link entries there, authors do not. *Decided 2026-12-06* (first proposed: only admins). Relations have no drafts; the rule of the space is kept by letting only those link who may approve drafts. For records the setting `admins_only` of the collection decides, which such spaces have by default.
- **Personal spaces:** a relation may start in a personal space and point to team content; a relation into a personal space must start in the same one. *Decided 2026-12-06* (first proposed: personal spaces linked only within themselves). A link from one's own notes to a customer record or a team entry helps its owner and costs the team nothing: only the owner reads both ends, so only they see it, and it goes along only in the export of the personal space. A link from team content into a personal space would be a promise the team cannot see, so it is refused when the relation is written, also for the undirected `related_to`, where the personal end is named as the source. When an entry is moved afterwards, the visibility rules still keep each end private.
- **Removing** needs the right to link at either end, so that the people responsible for a record can remove a wrong link to it.
- **Editions:** relations, with all their rules, are part of every edition. *Confirmed 2026-12-06.* Links written by systems instead of people come with the service accounts of the Pro edition and follow the same rules and roles.

### Limits, audit, export

- At most 100 relations per call, 500 per source, notes of at most 500 characters, pages of at most 200. A list skips relations the caller cannot see; it reads at most 5,000 of them per page and then continues with a cursor.
- `relation_add` and `relation_remove` are audited for the space whose right allowed the change, with the ID of the end in that space only.
- The export of a space writes `relations.json` with the relations that start in it and whose both ends the exporting user sees; a relation with an end in a personal space goes only into the export of that personal space.

## Left out

- Relations inside the answers of `get_knowledge` and `query_objects`.
- Traversals, joins between collections, searches by relation.
- Types of an organisation's own.
- Relations to a version of an entry (evidence as it was).
- Importing relations.
