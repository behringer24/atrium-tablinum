# Drafts and approval

An entry in a team space has one of four states: `draft`, `approved`, `rejected` (returned) or `archived` (see [Archive and context](archive-and-context.md)). All members can read and search only approved entries. Drafts and returned entries are visible only to their author and the curators of the space. Personal spaces have no drafts of their own; the only drafts in one are items that another user sent to its owner, who reviews them (see [sending to a colleague](sharing.md)).

## When an entry becomes a draft

- **Mandatory approval:** If the space has `require_approval`, entries by authors **and curators** are always drafts. Only admins of the space and instance admins save approved entries directly. A curator releases their own draft afterwards with `review_knowledge`, which makes publishing a deliberate step (see Rules below).
- **On explicit request:** `store_knowledge` with `draft=true` creates the entry as a draft in any team space, even without mandatory approval and even for admins. This is meant for the case where someone writes for a subject area that is not their own and the space's curator should check the content before publication. The assistant sets `draft` only if the user explicitly asks for it.
- **Moving:** An entry that somebody below admin moves into a space with mandatory approval becomes a draft there. Restoring an archived entry (`unarchive_knowledge`) brings back the state it had; only an author's entry goes back to review.

## Reviewing

Curators and admins of a space (instance admins in any team space) see the tool `review_knowledge`. Binding rules (`type=rule`) are set, changed and moved only by curators and admins of the space, in spaces with and without approval (see [knowledge types](design/knowledge-metadata.md)). Pending drafts are found with `list_knowledge` and `status=draft`; `whats_new` shows how many wait in each space the caller curates.

1. Load and read the draft with `get_knowledge`.
2. `review_knowledge` with `decision=approve` approves it. This makes it visible to all readers of the space and therefore needs `confirm=true` after asking the user.
3. `decision=reject` returns it to the author with a note (`note`, required). The author sees it as `review_note` on the entry.

Rules:

- **Own drafts.** In a space with mandatory approval a curator may release their own draft (the entries of curators start as drafts there, so the release is a conscious step with `confirm=true`). In a space without mandatory approval a draft exists only because somebody asked for a second look (`draft=true`); there a curator cannot release their own draft, another curator does that. Admins of the space and instance admins may always release their own drafts, so that nothing is ever left hanging when colleagues are absent or have left. In the audit log every release of one's own draft appears with `self`.
- Only drafts can be reviewed. Approved and returned entries cannot.
- A returned entry goes back into review as a draft with the author's next change (`update_knowledge`); the note is deleted in the process.
- Every review increases the entry's version and appears in the audit log with `approve` or `reject` (without the note).
- In a space without mandatory approval a curator who asked for a draft depends on another curator; if there is none, an admin resolves the deadlock.

## Collections

The records of [collections](collections.md) have no drafts. To keep the rule of a space with mandatory approval, only admins write the records of a collection there: a new collection takes this setting (`admins_only`) from its space. An admin of the space can open a collection to authors where the data needs no review, for example an inventory, and close it again with `manage_collection`. The description of a collection is written only by its admins and needs no approval. [Relations](relations.md) have no drafts either: in a space with mandatory approval only its curators and admins link its entries.

## Known limits

- Authors of a space with mandatory approval cannot change approved entries themselves (`update_knowledge` reports this); a draft alongside the approved version is not yet implemented.
- Notifications are off by default. An instance admin can switch them on, and curators are then told by mail or chat that a draft waits, and authors that it was approved or returned (see [notifications](design/notifications.md)). Without them curators find drafts only through `list_knowledge`.
