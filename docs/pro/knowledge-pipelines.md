# Atrium Pro: knowledge pipelines

This guide is for the **instance admins** and **space admins** of an organisation that runs the **Pro** edition, and for the people who run the server. A knowledge pipeline keeps a [collection](../collections.md) up to date from a database of another system: orders from the shop, partners from the CRM, articles from the website. On top of that, an [internal pipeline](#internal-pipelines-collections-computed-from-collections) computes further collections from the ones you have, for example the revenue per product and month. All of it is set up in the chat; the assistant writes the queries. Assistants then answer from current data with the exactness of collections, and every answer says where the data comes from and how current it is. The feature is called `pipelines` in the licence ([Atrium Pro](pro-edition.md#the-licence)).

## Contents

- [How it works](#how-it-works)
- [From a source to a statistic: the whole way](#from-a-source-to-a-statistic-the-whole-way)
- [Before you start](#before-you-start)
- [Setting up the worker](#setting-up-the-worker)
- [Connections](#connections)
- [Who may do what](#who-may-do-what)
- [Your first pipeline](#your-first-pipeline)
- [Internal pipelines: collections computed from collections](#internal-pipelines-collections-computed-from-collections)
- [Full runs and delta runs](#full-runs-and-delta-runs)
- [All or nothing](#all-or-nothing)
- [What happens to records the source no longer has](#what-happens-to-records-the-source-no-longer-has)
- [Day to day](#day-to-day)
- [Changing a pipeline](#changing-a-pipeline)
- [Taking a source away](#taking-a-source-away)
- [Security and data protection](#security-and-data-protection)
- [Limits](#limits)
- [When the licence ends](#when-the-licence-ends)
- [Troubleshooting](#troubleshooting)
- [FAQ](#faq)

## How it works

Next to the Atrium server runs a second, small program: the **worker** `atrium-etl`. Only the worker knows the address and the password of the other system. The server never talks to it.

1. The person who runs the server gives the worker a **connection**: which database, which account, which tables.
2. An instance admin **releases** the connection to the spaces that need it, with the tables they may read.
3. An admin of the collection designs a **pipeline** in the chat with an assistant: which query reads the data, and which column fills which field of the collection.
4. The worker checks the query, a **preview** shows up to 20 rows, and the admin **approves** the version.
5. From then on the worker runs the approved query, on a schedule or on request, and writes the records.

| Term | Meaning |
|---|---|
| Connection | A database the worker may read, with the list of permitted tables. It stands in the configuration file of the worker |
| Pipeline | Reads from one connection into one collection |
| Internal pipeline | Computes a collection from other collections, on the built-in connection `atrium` |
| Version | The query, the mapping and the settings of a pipeline. It is never changed: a change is a new version that is approved again |
| Run | One execution, full or delta |

The pipeline writes as a service account of its own, `etl-<name>`, which has rights in this one collection only and has no token. It is created and deleted with the pipeline. It is the **supplier** of the collection: nobody else changes its records, admins included ([Supplied collections](../collections.md#supplied-collections)).

**Sources:** MySQL and MariaDB, PostgreSQL, and databases that are connected to a **Metabase**, through its API. The direct connections are tested with MySQL 8.4, MariaDB 11.4 and PostgreSQL 17.

## From a source to a statistic: the whole way

This example goes through everything once: an instance admin connects a shop database and releases it to the space Sales, the admin of Sales brings orders and products into two collections, and on top of them builds a monthly statistic per product. The sentences in *italics* are what you say to your assistant; it writes the queries and calls the tools. Whatever changes something is shown to you first and waits for your confirmation.

| Step | Who | Result |
|---|---|---|
| 1. Connect | the person who runs the server, with an instance admin | Atrium can read the tables `orders` and `products` of the shop |
| 2. Release | instance admin | the admins of Sales may use these two tables |
| 3. Orders and products | admin of Sales | two collections that follow the shop every night |
| 4. Statistic | admin of Sales | a third collection, computed from the two |
| 5. Use | everybody in Sales | exact answers in the chat |

After step 2 the instance admin is no longer needed.

**1. Connect the shop.** The person who runs the server sets up the worker once, with the connection `shop` and the tables `orders` and `products` in its list ([Setting up the worker](#setting-up-the-worker)). The instance admin checks it:

- *"Test the connection shop."*
- *"Read the tables of shop."*

**2. Release it to the space.** The instance admin says:

- *"Release the tables orders and products of shop to the space Sales."*

Atrium says what this means before you confirm: every admin of Sales and of its collections can read these tables, except the blocked columns. Then tell the admin of Sales that the connection is there; Atrium sends no message about it.

**3. Bring in orders and products.** From here on the admin of Sales works alone:

- *"Which pipeline connections can we use?"* shows `shop` with the two released tables.
- *"Show me ten rows each from orders and products."* Clear up what the columns mean before you build on them: is the total net or gross, are cancelled orders in the table?
- *"Create a collection products in Sales with product number and category, the product number is the key."*
- *"Create a collection orders in Sales with order number, product number, order date and total, the order number is the key."*
- *"Create a pipeline from shop into products, every night at three, and one into orders, every night at ten past three."* Your assistant creates the two pipelines and proposes a version of each.
- *"Show me the previews."* Compare a few rows with the shop.
- *"Approve both and run them completely now."*
- *"How did the runs go?"*

The details of each step are in [Your first pipeline](#your-first-pipeline).

**4. Build the statistic on top.** This pipeline reads no other system but the two collections, so it needs no release. You must be admin of the result and of both sources, which the admin of Sales is:

- *"Create a collection product-statistic in Sales with product number, month, category, number of orders and revenue; product number and month are the key."*
- *"Create a pipeline that computes product-statistic from orders and products: orders and revenue per product and month, whenever one of the two changes."*
- *"Show me the preview."* Check one of its rows by hand: *"What is the total of the orders of product 4711 in November?"* must give the same number.
- *"Approve it."* The first run starts within a minute.

Here everybody who may read the statistic may also read orders and products, because all three are in Sales. If the statistic is meant for more people, for example in a space for the whole company, Atrium names those who would see the result but not the sources, and asks you separately ([Who may see the result](#who-may-see-the-result)).

**5. Use it.** Everybody in Sales can now ask: *"Which five products had the highest revenue in November?"* The answer is exact, comes from the collection and says how current it is. At night the shop is read, and the statistic follows by itself, at most once every 15 minutes.

**What to look after:** *"Is there a problem with a pipeline?"* shows it at any time, and [notifications](#day-to-day) tell you without asking. *"What depends on the collection orders?"* shows what is built on it before you change something.

## Before you start

- A licence with the feature `pipelines` (*"Show the Atrium licence."*).
- Access to the server, to add the worker to the Compose file.
- A way from the worker to the database: the same Docker network, the internal network, or HTTPS to Metabase.
- **An account in the source that can only read**, and only the tables you need. Do not use the account of the application.

```sql
-- MySQL, MariaDB
CREATE USER 'atrium_etl'@'<address of the worker>' IDENTIFIED BY '<password>' REQUIRE SSL;
GRANT SELECT ON shop.orders TO 'atrium_etl'@'<address of the worker>';
GRANT SELECT ON shop.products TO 'atrium_etl'@'<address of the worker>';

-- PostgreSQL
CREATE ROLE atrium_etl LOGIN PASSWORD '<password>';
GRANT USAGE ON SCHEMA public TO atrium_etl;
GRANT SELECT ON public.orders, public.products TO atrium_etl;
```

Leave out `REQUIRE SSL` only if the database offers no TLS and is reached through a network of its own.

If you can choose, read from a replica rather than from the production database.

## Setting up the worker

**1. The configuration.** Create `etl-config.yaml` next to your `docker-compose.yml`:

```yaml
worker:
  name: etl-1                    # a fixed name, see below

connections:
  shop:
    type: mysql                  # mysql (MySQL and MariaDB), postgres or metabase
    host: db.example.internal
    database: shop
    user: atrium_etl
    password_env: SHOP_DB_PASSWORD
    timezone: Europe/Berlin      # the zone in which the source stores its times
    tables: [orders, products, customers]  # only these tables can be read
    blocked_columns:
      customers: [iban, tax_number]
```

Passwords never stand in this file: `password_env` names an environment variable, `password_file` a file with the password.

Give the worker a **fixed name**. Without one it is called like its container and counts as a new worker every time the container is made again.

If you changed `collections.team_max_objects` or `collections.team_max_bytes` in the `config.yaml` of the server, give the worker the same values, because it checks the limits itself (without them it knows only the limits set with `admin_quotas`):

```yaml
quota:
  team_max_objects: 1000000
  team_max_bytes: 1073741824
```

**2. The service.** Add it under `services:` in `docker-compose.yml`:

```yaml
  atrium-etl:
    image: ghcr.io/behringer24/atrium-etl:0.12.0   # always the version of the server
    restart: unless-stopped
    mem_limit: 256m
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    environment:
      DATABASE_URL: postgres://atrium_app:${APP_DB_PASSWORD}@postgres:5432/knowledge
      SHOP_DB_PASSWORD: ${SHOP_DB_PASSWORD}
    volumes:
      - ./etl-config.yaml:/etc/atrium-etl/config.yaml:ro
    depends_on: [server]
    networks: [atrium]
```

The worker uses the database of Atrium with the account of the server. It needs no port and does not belong into the network of the reverse proxy. If the source runs in another Docker network, add that network as well. The server has to run the official image (`ghcr.io/behringer24/atrium-tablinum`) in the same version.

**3. The password.** Put `SHOP_DB_PASSWORD='…'` into `.env`, in single quotes, so that a `$` in it stays as it is.

**4. Check and start.**

```bash
docker compose run --rm --no-deps atrium-etl -check-config
docker compose up -d
docker compose logs --tail 20 atrium-etl
```

`-check-config` reads the file and the passwords and stops; it does not connect to the source. The server creates the tables of the pipelines at its start.

**5. Test the connection** in the chat:

- *"Which pipeline connections are there?"* (`admin_pipeline_connections`, action `list`)
- *"Test the connection shop."* (`test`): version, time zone and clock of the source.
- *"Read the tables of shop."* (`introspect`), then *"Which columns does orders have?"* (`tables`)

**After a change** to `etl-config.yaml`: `docker compose restart atrium-etl`. After a change in `.env`: `docker compose up -d atrium-etl`. **At an update** pull and start the server and the worker together. If one of them is left behind, Atrium says so: *"Show the Atrium health."* has a check `pipeline_workers`, which fails when a worker runs another version than the server for more than five minutes, when a worker is silent, or when active pipelines have no worker at all. The list of the connections and `problem` of a pipeline name both versions too. It is a warning: runs are not stopped.

## Connections

### Settings

| Key | For | Meaning |
|---|---|---|
| `type` | all | `mysql`, `postgres` or `metabase` |
| `tables` | all, required | The permitted tables, written as in the source |
| `blocked_columns` | all | Columns no query may name, per table |
| `timezone` | all | The zone in which the source stores times without a zone; default `UTC` |
| `page_size` | all | Rows per query, default 2000; at most 20000, with Metabase 2000 |
| `pause`, `timeout` | all | Pause between two pages (default `200ms`), time limit of a query (default `2m`) |
| `host`, `port`, `database`, `user` | `mysql`, `postgres` | Address and account; the port only if it is not the usual one |
| `password_env` or `password_file` | `mysql`, `postgres` | Where the password is |
| `schema` | `postgres` | The one schema that is read, default `public` |
| `tls` | `mysql`, `postgres` | `verify` (default), `require` (encrypted, the certificate is not checked) or `disable` (only in a network of its own) |
| `ca_file` | `mysql`, `postgres` | The certificate authority, if the server uses one of its own |
| `url`, `database_id` | `metabase` | Address of Metabase and the number of the database in it |
| `api_key_env` or `api_key_file` | `metabase` | Where the API key is |
| `dialect` | `metabase` | `mysql` (default) or `postgres`: the kind of the database behind Metabase |
| `basic_auth_user`, `basic_auth_password_env` or `basic_auth_password_file` | `metabase` | For a proxy in front of Metabase that asks for a password |
| `ignore_offsets` | `metabase` | `true` if Metabase labels local times with an offset that is not theirs |

A key that Atrium does not know is an error, so a typing mistake does not go unnoticed. One missing password stops the whole worker, and its log names the value.

### Through Metabase

```yaml
connections:
  sales:
    type: metabase
    url: https://metabase.example.com
    api_key_env: METABASE_API_KEY
    database_id: 2
    dialect: mysql
    timezone: Europe/Berlin
    tables: [orders, customers]
```

Create the API key in a group of its own that may run native queries on this database only. In the open-source edition of Metabase the key also has the rights of the group "All Users". The key can therefore read the whole database; the list of tables in the worker is what limits the pipelines.

Compare the first preview with the source, above all **times** and **amounts**: Metabase can shift times to its report time zone and round decimal numbers. Set `ignore_offsets` for the one, and let the query return the amount as text for the other (`CAST(total AS CHAR)`).

## Who may do what

The instance admin decides which space may use which data. The people who know the data build the pipelines.

| | Admin of the collection | Instance admin |
|---|---|---|
| test a connection, read its tables | no | yes |
| release a connection to a space, take the release back | no | yes |
| look at the data (`tables`, `query`) | the released tables | all tables of the connection |
| create a pipeline | yes, on a released connection | if they may manage the collection |
| propose, preview, approve | yes, on the released tables | yes |
| run, pause, resume, stop, allow a held deletion, delete | yes | yes, for every pipeline |

For an [internal pipeline](#internal-pipelines-collections-computed-from-collections) no release is needed; whoever proposes, previews or approves it must be admin of the target **and** of every source, instance admins included.

"Admin of the collection" is the admin of its space or, for a [collection with members of its own](pro-edition.md#collections-with-members-of-their-own), its admin. They see only the pipelines of their collections and only the connections released to their spaces.

**Releasing a connection.** *"Release the table orders of shop to the space Sales."* (`admin_pipeline_connections`, action `grant`, after your confirmation)

- **A release is a decision about data.** Everybody who is admin of the space or of one of its collections, now or later, can read every row and every column of the released tables, except the `blocked_columns`, and bring the data into their collections. To release less, create a view in the source and release that.
- **It names tables, and only adds.** *"Release customers of shop to Sales as well"* adds one table; what is released already stays. `list` shows all releases.
- *"Release all tables of shop to Sales"* releases every table the connection allows at that moment. A table that is added to `tables` in the configuration later is not released by itself: say the sentence again.
- It holds for this space, not for spaces below it. Personal spaces get none.

**Taking it back.** *"Take the table customers of shop back from Sales"* takes one table back and leaves the others; *"Take the release of shop to Sales back"* ends the whole release (`revoke`). Atrium first tells you which pipelines depend on the release. Those that read a table taken back fail at their next run with the reason, and their collections stay as they are. A version that an instance admin approved needs no release and goes on: pause its pipeline if it should stop.

**When instance admins do not read all spaces** ([content separated from operations](pro-edition.md#separating-content-from-operations)), they still see and operate every pipeline and may propose, preview and approve versions of those that read another system: they hold the connection and can look at its data anyway. Only to create a pipeline they have to add themselves to the space first, because that takes the writing away from the people there. All of this is in the audit log. The rows of a preview an instance admin asked for are not shown to the admins of the space, because it may read tables that are not released to them.

## Your first pipeline

You need a collection with a **key**, for example the order number: the key decides whether a row creates a record or updates one. Create it first ([Collections](../collections.md)). In a collection that is filled already, the pipeline takes over the writing.

You must be admin of the collection, and unless you are an instance admin the connection must be released to its space ([Who may do what](#who-may-do-what)).

**1. Look at the data.** *"Show me ten orders from shop with number, status and total."* (`query`) Your assistant writes a query; the worker checks it and only reads. This way you find out what a status means and whether a time is local, before anything is written.

**2. Create.** *"Create a pipeline 'Orders' from the connection shop into the collection orders."* (`admin_pipelines`, action `create`, after your confirmation) This creates the service account and makes it the supplier. **From now on nobody else writes the records.**

**3. Propose a version.** *"Propose a version: order number, status, total and date, every night at three."* (`propose`) Your assistant writes the query and the mapping:

```sql
SELECT o.id, o.order_no, o.status, o.total, o.created_at
FROM orders o
WHERE o.id > {{after}}
ORDER BY o.id
LIMIT {{limit}}
```

Large tables are read page by page. `{{after}}` and `{{limit}}` are filled in by the worker; the column the pages follow (here `id`) must be unique and rising. A date and time goes into a date field with the conversion `date`.

The query is checked at once and again by the worker. Permitted is one reading query on the tables of the list, with named columns: no `SELECT *`, no blocked column, nothing that writes. A few rules of writing follow from that; the message says which one a query breaks:

- A number stands apart from the next word (`1.5 AS factor`), and a name that starts with a digit is quoted.
- In PostgreSQL a table or its alias never stands alone as a value: name the columns (`o.total`, not `o`), and write a column that is named like its table with the table in front (`o.customer`).
- In PostgreSQL the alias of a table has no list of column names (`orders o`, not `orders o(a, b)`).
- Only the usual functions for numbers, texts, dates, lists and JSON may be called, not those your own database defines. If you miss one, tell us; until then a view in the source can do the work.
- Tables are joined with `ON` or `USING`, not with `NATURAL JOIN`.
- A subquery has one pair of parentheses: `(SELECT ...)`. `{{after}}`, `{{limit}}` and `{{since}}` have a space, a comma, a comparison or a parenthesis on both sides.

**4. Preview.** *"Show the preview of Orders."* (`preview`) Up to 20 rows, as they would be written, and what would be refused. Compare some of them with the source.

**5. Approve.** *"Approve version 1."* (`approve`, after your confirmation) The schedules start.

**6. First run.** *"Run Orders completely now."* (`run`, kind `full`) *"How did it go?"* (`runs`) shows how many records were created, changed and refused.

## Internal pipelines: collections computed from collections

An internal pipeline fills a collection from **other collections**: it joins, filters and sums them with one approved query and keeps the result up to date. *"Build a monthly statistic per product from products and orders."* The result is an ordinary collection that assistants query exactly. No language model takes part in a run: the numbers are computed by the database.

The sources can come from another system through a pipeline, be computed themselves, or be kept by hand. An example from the beginning is in [the whole way](#from-a-source-to-a-statistic-the-whole-way).

### What you need

- The feature `pipelines` in the licence, and a running worker. It needs no connection for this: an `etl-config.yaml` without `connections` is enough.
- **You manage the target collection and every source** (admin of their spaces or of the collections). A release is not needed. An instance admin in an organisation where [content is separated from operations](pro-edition.md#separating-content-from-operations) becomes an admin of these spaces first.
- The sources are collections of team spaces. Personal collections cannot be read.
- The target is a collection with a **key**, for example product and month.
- PostgreSQL 16 or newer as the database of Atrium. The Compose file of Atrium brings a newer one.

### Building one

**1. Create.** *"Create a pipeline 'Product statistic' on the connection atrium into the collection product-statistic."* `atrium` is the name for the collections themselves. From now on nobody else writes this collection.

**2. Propose.** *"Propose a version: revenue and orders per product and month, with the category from products, whenever a source changes."* Your assistant names the sources with the fields it needs and writes the query:

```sql
WITH sales AS (
  SELECT product_id, date_trunc('month', order_date)::date AS month,
         count(*) AS orders, sum(total) AS revenue
  FROM orders
  GROUP BY product_id, date_trunc('month', order_date)::date
)
SELECT s.product_id, s.month, p.category, s.orders, s.revenue
FROM sales s JOIN products p ON p.product_id = s.product_id
```

The query sees only the named fields of the named sources, and may use a fixed list of functions for sums, dates, texts and numbers. If a function is refused, the message names it.

**3. Preview.** The preview computes everything and shows 20 rows, the number of rows, keys that appear twice, and what would be created, changed and deleted. It also says how many values of a source are missing because they did not fit their field: a sum leaves them out.

**4. Approve.** The approval makes the service account of the pipeline a **reader of every source**. The admins of a source see it in the list of members; if they remove it, the pipeline stops.

### Who may see the result

People who may read the result but not every source would learn something they could not see before: a sum over one order is that order. If there are such people, the approval stops and names them. Look at the list, then decide:

- *"Yes, exactly these people may see the result."* The confirmation holds for this version and these accounts, and is in the audit log.
- Or give the result to fewer people first.

If somebody else can read the result later, because they joined a space or a group or lost access to a source, the **next runs are blocked** until you confirm again (*"Confirm the readers of Product statistic."*). What is already in the collection stays visible to them in the meantime: check who may read a collection before you add somebody.

### When it runs

- **When a source changes** (`on_update`): the worker looks every 30 seconds. At most one run per 15 minutes (`min_interval`, at least 5 minutes), however many changes there were.
- **On a schedule**, as with other pipelines. Take one, alone or in addition, when the query uses the current date ("the last 30 days"): time passing is not a change of a source.
- **By hand:** *"Update Product statistic now."*

**Chains.** A computed collection can be the source of the next one. A run waits until the pipelines further up are through, for an hour at most, so that a collection at the end of a chain is computed once and not after every step. If one further up fails, is held or paused, the others go on with what it published last, and `problem` names it. Circles are refused.

*"What depends on the collection orders?"* (`graph`) shows what a collection is computed from and what is computed from it.

**After a failure** the worker tries again after 5, 15 and 60 minutes, then only when a source changes or you start it. A held run is not repeated by itself.

### What to know

- **All or nothing.** All sources are read in the same state, and the result replaces the old one in one step. If anything goes wrong the collection stays as it was.
- **`as_of`** is the oldest date of the sources, not the time of the computation.
- **Deleting.** Records that are no longer in the result are deleted by default; more than 10 % at once hold the run. What is **deleted in a source stays in the result until the next run**. For personal data, use `on_update` or run the pipeline after the deletion, and think of the backups.
- **An incomplete source blocks the run.** That happens when its pipeline skipped rows (`on_error: skip`), when it runs in batches because it is very large, or when it has a new version and no full run since. A source whose pipeline has only a delta query becomes complete again with the first run after a new version. If a few missing rows do not matter, allow it for the source (`allow_incomplete`); the result is then marked incomplete as well.
- **A changed field blocks the run** if the pipeline reads it. Other fields can change freely.
- **Names.** Messages and the source line of the result name a source only to people who may read it.

### Limits of an internal run

All sources of a run together at most 2 million records and 1 GB, the result at most 500,000 records, the query at most 10 minutes. The person who runs the server can change this in `etl-config.yaml`:

```yaml
transform:
  max_source_rows: 2000000
  max_source_bytes: 1073741824
  max_result_rows: 500000     # at most publish.max_rows
  timeout: 10m
```

The sources are copied into temporary tables in the database for the time of a run, so leave room for them on its disk. One internal run at a time per worker; they do not hold up the runs from other systems.

## Full runs and delta runs

This is about pipelines that read another system. An internal pipeline always computes everything.

| | Full run | Delta run |
|---|---|---|
| Reads | everything | only what changed since the last run |
| Finds changes | all | only those that move the time of the last change |
| Finds deletions | yes | no |
| Good for | small tables; once a night | large tables; every few minutes |

A delta run needs a column with the **time of the last change** (the watermark, for example `updated_at`) and a query of its own with the condition `updated_at >= {{since}}`. It reaches back 5 minutes further than needed, so that nothing slips through. The first run must be a full one.

**Plan a full run now and then**, also beside delta runs, for example every night: only a full run notices deleted rows and changes that leave the time column alone.

**Schedules:** `every 15m` (at least 5 minutes), `hourly`, `daily 03:00 Europe/Berlin`. Without a schedule a pipeline runs only on request.

## All or nothing

A run first reads everything from the source and then changes the collection **in one step**. Whoever asks a question meanwhile gets the records from before the run; a moment later all of the new ones. A run that fails, is stopped, is held or loses its worker changes nothing at all, and `as_of` stays where it was.

**Very large runs** are the exception. Above 500,000 rows a run is written in batches of 1000: readers can then see a mixture while it is going on, and a run that breaks off leaves what it wrote. The next run puts that right. The person who runs the server can lower the limit in `etl-config.yaml`, for a small host:

```yaml
publish:
  max_rows: 200000     # default 500000, at most 1000000
```

## What happens to records the source no longer has

You decide it per version (`delete_policy`). It takes effect in full runs only.

| Setting | What happens |
|---|---|
| `keep` (default; for internal pipelines `delete`) | They stay |
| `mark` | A yes/no field of your choice is set to *no*, and back to *yes* when the record returns |
| `delete` | They are deleted |

**Protection against a broken source.** If the source returns no rows, or if more than 10 % of the records would go (`max_delete_percent`), the run ends as **`held`** and changes nothing: nothing is deleted or marked, and new and changed rows are not written either. (Above the limit for [very large runs](#all-or-nothing) they are.)

Look at the source first: is the table empty, was a filter changed, are rows really gone? If it is right, say *"Allow the deletion for Orders."* (`allow_delete`, after your confirmation) and run it again; that run then writes everything. The permission is for the next full run that ends well and is then used up, whether or not there was something to delete.

**`keep` and rankings.** If the key is a position ("place 1 to 20") and the source returns fewer rows one day, the old places stay with `keep`. Use `delete` there.

## Day to day

**Let Atrium tell you.** If [notifications](../user/05-instance-admin.md#notifications) are switched on, choose the event `task_failed` for a connection: *"Send a notice to the instance admins when a background task fails."* (`admin_notifications`) By mail it reaches the instance admins and the admins of the collection. You get one notice when a pipeline begins to fail or is held, with its name and the reason, and one when it works again, not one for every repeated run.

**Without notifications, look regularly.** *"Is there a problem with a pipeline?"* (`admin_pipelines`, action `list`) shows it: the field `problem` says that a connection is missing, that the worker gives no sign of life, or that the last run failed or was held. Readers see it by the date: every answer from the collection names `as_of`, and a failed or held run leaves that date where it was.

| You want to | Say |
|---|---|
| see the state and the next runs | *"Show the pipeline Orders."* (`get`) |
| see the last runs | *"Show the last runs of Orders."* (`runs`) |
| run it now | *"Update Orders now."* (`run`, `full` or `delta`) |
| stop a run | *"Stop the run of Orders."* (`stop`). The records stay as they were |
| interrupt it, for maintenance of the source | *"Pause Orders."* (`pause`), later *"Resume Orders."* (`resume`) |

A run that failed does no harm: the next one starts again and changes only what differs.

**Refused rows.** By default a run stops at the first row that does not fit the collection. With `on_error: skip` it writes the others and reports the refused ones. With `lenient` values that do not fit a field are kept beside the fields (`extra`) instead of refusing the row.

All steps, previews included, and all runs are in the audit log (`pipeline_…`), under the name of the collection; the log filtered by the space shows them too. Looking at pipelines and connections (`list`, `get`, `runs`, `tables`, `result`) counts against the limit of reads per minute, everything else against the limit of writes.

## Changing a pipeline

*"Add the currency to Orders."* Your assistant proposes a new version, you look at the preview and approve it. Until then the old version runs on.

**Changing the collection.** Before each run the worker checks that fields and mapping still fit. If somebody renames or removes a field the pipeline fills, it stops with a message instead of writing into the wrong field. Propose a version that fits the new fields.

## Taking a source away

In this order:

1. *"Delete the pipeline Orders."* (`delete`, after your confirmation) The records stay and are written by people again, and the collection names the deleted pipeline as their source until an admin of the collection changes that; the service account is deleted with it. This works also for an instance admin who may not read the collection. An archived collection has to be restored first. The short name is free for a new pipeline at once. In the audit log the old account stays, as `etl-orders.deleted-<date>-<id>`, so that its runs keep their name; no list of accounts shows it. Deleting the collection deletes its pipeline and the account in the same way.
2. Delete the collection if its data must go too. Backups contain it until they expire.
3. Remove the connection from `etl-config.yaml` and its password from `.env` and the Compose file, then run `docker compose up -d atrium-etl` and `docker compose restart atrium-etl`. The connection leaves the list when the worker starts. If it was the last one, you can remove the service.
4. Delete the account or the API key in the source.

If you remove the connection first, its pipelines say so in `problem`, waiting runs fail after two minutes, and you can still delete them.

## Security and data protection

- **The passwords are only with the worker**, never in the database of Atrium or in a chat.
- **Instance admins decide which data a space may use**, by releasing named tables. On these the admins of the collections design, approve and start pipelines; the worker checks the release before every run ([Who may do what](#who-may-do-what)). The assistant can propose a version, but nothing takes effect without your confirmation.
- **The worker only reads the source**: in read-only transactions, with time limits, and only the tables of the list. With Metabase the query check is what guards this. An account that can only read is the second lock; do not leave it out. For blocked columns the source can help too: grant the account only the columns you need (`GRANT SELECT (id, total) ON ...`, in MySQL, MariaDB and PostgreSQL). If the source has functions of its own that read other tables, the account should have no right to run them.
- **Everybody who may read the collection sees all of its data.** Choose the space accordingly, and bring in only the columns that are needed. Put columns such as bank details or tax numbers under `blocked_columns`. If the source holds personal data, clear the purpose and the deletion with your data protection officer; for that data `delete` usually fits better than `keep`.
- **Previews and looks at the data pass through your chat**, and so through the provider of your assistant. Atrium keeps the rows for one hour (a preview for 24 hours). The records of a normal run do not pass through a chat.

## Limits

- One worker works off its runs one after another. A long run delays the others; put sources that must not wait for each other on workers of their own.
- No transformations beyond the query itself (to compute from what is already in Atrium, use an [internal pipeline](#internal-pipelines-collections-computed-from-collections)), and nothing is ever written back into the source.
- Collections have no field for date and time: use the date, or the time as text in UTC (conversion `utc`).
- A collection has one supplier. Data from two sources belongs in two collections; an internal pipeline can join them into a third.
- Through Metabase, `GROUP_CONCAT` in MySQL cuts long lists at the limit of the database server (1024 bytes by default). With a direct connection the limit is 1 MB.
- The history of the runs is kept without an end.

## When the licence ends

Pipelines that are running keep running, and the data stays. You can still list, run, pause, stop and delete them and allow a held deletion. What needs the feature is what is new: creating, proposing, previewing, approving and resuming, testing and reading connections, and releasing one to a space. A release can still be taken back.

## Troubleshooting

`docker compose logs atrium-etl` shows what the worker is doing.

| Problem | What to try |
|---|---|
| `No worker has reported yet` | The worker is not running or does not reach the database of Atrium. Look at its log |
| The worker stops at once | A password is missing or the configuration has a mistake; the last line of the log names it |
| `The worker … has given no sign of life` | It has been stopped for more than two minutes. Its runs wait until it is back |
| `The worker … runs version …, the server …` | One of the two was not updated. Pull and start both in the same version (`docker compose pull`, then `docker compose up -d`) |
| `No worker has the connection …` | The connection is no longer in `etl-config.yaml`, or the worker was not restarted after it was added |
| The source refuses the login | Password, or the address from which the account may log in |
| The certificate is not accepted | Name the certificate authority in `ca_file`. `require` encrypts without checking the certificate |
| Times are off by one or two hours | `timezone` of the connection; with Metabase also `ignore_offsets` |
| MySQL does not know the time zone | Load the time zone tables of the MySQL server (`mysql_tzinfo_to_sql`), or use `UTC` if the source stores UTC |
| A table is not permitted | Add it to `tables` and restart the worker. The account in the source needs the right as well |
| The worker says that the name `atrium` is reserved | Rename the connection in `etl-config.yaml`; its pipelines have to be made again under the new name |
| The run ended as `held` | See [the protection against a broken source](#what-happens-to-records-the-source-no-longer-has) |
| Rows are refused | *"Show the report of the last run."* Usually a value does not fit the type of the field |
| A key appears twice in the result of an internal pipeline | Usually a join that multiplies rows: sum first, then join |
| `the query failed: a text is not a valid number …` | An internal pipeline casts a text field. The message leaves the value out; look at the source |
| A function is not permitted | Ask your assistant to write it another way. The list is short on purpose |
| An internal run waits for another pipeline | *"Show the graph of Product statistic."* and look at the one it names |
| People may read the result but not every source | See [Who may see the result](#who-may-see-the-result) |
| A changed row does not arrive | The change did not move the time column. Start a full run |

## FAQ

**Does the pipeline change anything in the other system?** No. It only reads.

**Do I have to know SQL?** No, your assistant writes the queries. You should know the data well enough to judge the preview, or have somebody beside you who does.

**Can a space admin set up a pipeline?** Yes, for the collections they manage, once an instance admin has released a connection to the space ([Who may do what](#who-may-do-what)).

**Can a pipeline build on another one?** Yes. An [internal pipeline](#internal-pipelines-collections-computed-from-collections) computes a collection from other collections, whatever fills them, and follows their changes by itself.

**Can I correct a record by hand?** Not while the pipeline supplies the collection: the next run would overwrite it. Correct it in the source. Your own remarks belong in a second collection, linked with [relations](../relations.md).

**Does a pipeline count against the user limit?** No. The limit counts people.

**Will I be told when a run fails?** Yes, if notifications are switched on and `task_failed` is chosen for a connection ([Day to day](#day-to-day)). Otherwise look at the list of the pipelines regularly.

**What happens during an outage of the source?** The run fails, the records stay as they were, and the next scheduled run tries again.

**How is this different from a service account with a script?** The script is yours: you write, run and monitor it, and it can read any system. A pipeline needs no code, but reads databases and the collections of Atrium only. See [Connecting other systems](service-accounts.md).
