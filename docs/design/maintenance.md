# Database maintenance

**Status:** built (see the [changelog](../../CHANGELOG.md)). This note records the decisions and their reasons; the guide for instance admins is [Rebuilding tables and indexes](../user/05-instance-admin.md#rebuilding-tables-and-indexes). It is about letting an instance admin see and remove the room that Postgres keeps but does not use.

## The case that led to it

On a test instance the daily report said *Database size 222.0 MB, largest tables collection_objects 158.0 MB, collection_import_rows 29.1 MB, chunks 19.1 MB*. The only collection held 106 records, about 115 KB as JSON. The tables were healthy: `collection_objects` had 424 kB, 106 live and 0 dead rows. The room was in the **indexes** (the primary key alone took 19 MB for 106 UUIDs), and in `collection_import_rows`, which was empty and still took 29 MB. A large import and its deletion some days earlier had left the files at their peak size.

`REINDEX TABLE CONCURRENTLY collection_objects` brought the indexes from 158 MB to 120 kB and `VACUUM FULL collection_import_rows` brought the table from 29 MB to 16 kB, about 187 MB of 222 MB in total. Nothing was lost.

This is how Postgres works, not a fault: autovacuum makes the room of deleted rows reusable but gives no file space back, and indexes shrink only when rebuilt. It does no harm in normal use (the room is reused). It shows when a big import is deleted again, a collection is replaced, or many entries are archived and removed, and then the figures in the report are far above what the data justifies. A customer cannot tell this from a leak, and most will not be able to run `psql` on the host.

## Goals and non-goals

- An instance admin can **see** which tables and indexes are far larger than their rows justify and what a rebuild is expected to give back, without a shell on the host.
- An instance admin can **rebuild** them on explicit request, after a confirmation, with the sizes before and after, and without stopping reads and writes for the usual case.
- Nothing runs by itself. A daily report may point at it, nothing more.
- Not a general database console: no free statements, no names taken from the caller that were not in the plan, no tuning of Postgres, no backups, no data repair.
- Not a replacement for the monitoring of the host. Disk space of a database on another host is still out of sight (see [Disk space and database size](../user/05-instance-admin.md#disk-space-and-database-size)).

## Principles

- **Reading and changing are different tools' worth of risk.** `admin_health` stays read-only. The new tool has a read-only action (`plan`) and a changing one (`run`); only `run` needs a confirmation and is audited.
- **Only what the plan lists can be run.** `run` takes names, but each name is checked against a fresh plan and quoted as an identifier. The statements are fixed templates (`REINDEX INDEX CONCURRENTLY %I.%I`, `VACUUM (FULL, ANALYZE) %I.%I`); the schema is Atrium's own, `public`.
- **The least blocking way first.** The default is `REINDEX ... CONCURRENTLY`: readers and writers go on, the lock is short at the start and the end. `VACUUM FULL` blocks the table and is a second, stricter mode that is off unless the operator allows it.
- **Check before, report after.** Free disk space, the right of the database account and a second run in parallel are checked before anything starts. The answer names the size of every object before and after.
- **Same rights model as the indexes of collections.** Changing the schema's objects needs the account that owns them. With the separate accounts of the [deployment guide](../deployment.md) that is `atrium_migrate` (`database.migration_url`), used for the duration of a run and closed again, exactly as for the indexes on fields. Without it the one account of the server does it. A run with an account that does not own the object refuses with a message and changes nothing.
- **Off by default where it can lock.** `maintenance.allow_rewrite` is `false` by default. The concurrent rebuild needs no switch: it is explicit, confirmed and audited.

## The tool

A new tool `admin_maintenance`, for instance admins. It is not in the Pro table and collides with no name in the Pro overlay (checked).

| `action` | What it does | Changes data |
|---|---|---|
| `plan` | Lists the candidates with size, estimated gain and the mode that fits, plus invalid indexes left over from an interrupted rebuild | no |
| `run` | Rebuilds the objects named in `objects` (default: every candidate of the plan) in `mode` (`reindex`, default, or `rewrite`). Without `confirm=true` it only says what would happen | yes, after `confirm=true` |
| `status` | Progress and result of the last run | no |

Parameters of `run`: `objects` (names from the plan, at most 50), `mode`, `confirm`.

### What `plan` reports

For each candidate: the name, whether it is a table or an index, its table, its size, the live rows the catalogue knows (`pg_stat_user_tables.n_live_tup`, `reltuples`), why it is a candidate, the **expected gain** (an upper bound, see below), the mode (`reindex` for an index and for a table's indexes, `rewrite` only for a table) and whether this instance may run it. Also: the total of the expected gain, the free disk space, whether the account may run it, and invalid indexes.

Candidates are found with the catalogue only, with no row read, like the size in the daily report. The first version uses two rules, to be tuned with the figures of the case above and of an instance that has seen no large import:

- an **index** of at least 8 MB that is at least 5 times as large as the heap of its table (the case: 19 MB, 30 MB, 34 MB and 71 MB against 424 kB);
- a **table** whose heap is at least 8 MB and holds fewer than one live row per 2 KB (an empty table that takes 29 MB; wide rows are not counted, because long texts live in TOAST, outside the heap).

A GIN index may be larger than its table without being bloated, so the rule says "candidate", not "bloated". The plan cannot know the result before the rebuild, which is why the expected gain is an **upper bound** (the size minus a floor of 1 MB or the heap size, whichever is larger) and the answer after the run is what counts. `pgstattuple` would measure it exactly, but it is an extension that needs a superuser to create; Atrium does not ask for that.

### What `run` does

1. Refuses unless the account may rebuild the objects, no other run is queued or under way (a unique index on `maintenance_runs` allows one active row), and the free disk space is at least the size of the biggest object (they are rebuilt one after the other), plus the warning limit of `storage.warn_free_gb`. A concurrent rebuild writes a new index next to the old one before it drops it. The size of a table counts with its indexes and TOAST.
2. Without `confirm=true` answers with what it would do: the objects, the mode, what is locked and for how long it usually takes (a duration is not promised), the room it needs and the room it is expected to return. The assistant has to show it to the user and ask.
3. With `confirm=true` queues the run as a row in `maintenance_runs` and returns at once with the first state. The periodic task `maintenance` (every 15 seconds, like the one for the indexes of collections) takes the oldest queued run. A rebuild of a large index can take longer than a tool call may wait. `status` shows the objects with their state and sizes. A run that was under way when the server stopped is marked failed at the next start, so that it does not keep the next one out.
4. Rebuilds one object after the other, smallest first, with `lock_timeout` of a few seconds so that it never queues behind a long transaction and blocks everybody behind itself. A timeout skips the object and goes on; the answer names it.
5. Removes an invalid index that an interrupted concurrent rebuild leaves (`*_ccnew*`, `indisvalid = false`) before the next object and at the end.
6. Measures again and writes the result: for each object the size before and after, in total the room given back. It also runs `ANALYZE` on a table after a rewrite.

`rewrite` (the table is rewritten under an exclusive lock) is for tables, not for indexes, and only when `maintenance.allow_rewrite` is true and the table is small enough to be quick (at most 1 GB; larger ones are left to the operator, with the manual steps in the operations guide). The confirmation names the lock.

### Audit

One entry `maintenance_run` per run: mode, the number of objects, the bytes before and after, the account used and the result (done, partly, refused). The names of tables and indexes are part of the schema, not of any content, and are listed in the details. `plan` and `status` are reads and are not audited, like `admin_health`.

### Notifications

None in the first version; the answer of the tool and the audit log are the record. A mail "maintenance finished" would add one event, one template and one more thing to configure for little.

## The hint in the daily report

In the block "System" a line *Maintenance: 3 tables or indexes take much more room than their rows justify, up to 187.0 MB could be given back* with the words "Ask your assistant for the maintenance plan" (information only, not a reason to send the report), from the same catalogue query as the plan. Without candidates the line is left out. This is the only pointer; the report never runs anything.

## Configuration

```yaml
maintenance:
  allow_rewrite: false    # true allows mode rewrite (VACUUM FULL), which locks the table while it runs
```

Nothing else is needed: the thresholds of the plan are constants in the code until a real instance shows a need to change them, and the account is the same one that builds the indexes of collections.

## What is tested

- A table and its indexes bloated on purpose (insert a few ten thousand rows, delete them) are candidates; a normal table is not; the sizes after a run are smaller; the data is the same.
- `run` without `confirm` changes nothing; a name that is not in the plan is refused; the statement is built from the quoted name.
- A second run at the same time is refused; low disk space refuses before anything starts.
- Reads and writes (a search, a store) go on during a concurrent rebuild.
- With the restricted account of `ATRIUM_TEST_RESTRICTED` the run uses the owner account; with an account that owns nothing it refuses without a change.
- An interrupted rebuild leaves an invalid index that the next plan names and the next run removes.
- The audit entry carries the numbers; `plan` and `status` write none; the tool list stays within its budget.

## Steps

All three were built together: the catalogue query, `plan` and `status` and the hint in the report; `run` for indexes (`reindex`) with the audit entries; `run` for tables (`rewrite`) behind `maintenance.allow_rewrite`. The guide for instance admins also gives the manual `psql` steps for an operator who does not want the tool.

## Open questions

- **The thresholds** (8 MB, factor 5, 2 KB per row) fit one observed case. They need a second instance with real data, and a look at what a normal GIN index of a large collection looks like, before they are fixed.
- **Should `run` be allowed on a Postgres that is not a plain container?** On a managed service the account is often not the owner and `REINDEX` may be restricted by the provider. The refusal is the answer; no workaround is planned.
- **A rebuild after every large import by itself.** Not planned: it needs the room and may lock. The hint in the report and the explicit tool are the middle way. To be reconsidered if customers ask for it.
