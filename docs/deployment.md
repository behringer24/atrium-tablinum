# Deployment and reverse proxy

For a step-by-step installation from an empty host see [Installing Atrium](user/00-installation.md); this page is the reference for operating variants, proxies and database accounts.

The Go server only speaks HTTP (`instance.listen`, default `:8080`). TLS termination is **not part of the server** and is solved differently depending on the environment. The bundled nginx + certbot is therefore optional.

## Operating variants

| Variant | Who terminates TLS | Compose call |
|---|---|---|
| **A – Bundled** (server without existing infrastructure) | nginx + certbot from this repo | `docker compose --profile proxy up -d` |
| **B – Own reverse proxy** (nginx, Traefik, Caddy, HAProxy, Ingress …) | existing proxy | `docker compose up -d` (without profile) |
| **C – Tunnel/platform** (Cloudflare Tunnel, Tailscale Funnel, PaaS) | tunnel or platform | `docker compose up -d`, tunnel separately |

Common rules for all variants:

- `instance.base_url` is always the **public HTTPS address** that Claude/ChatGPT see.
- `instance.trusted_proxies` contains the IPs/CIDRs of the proxies whose `X-Forwarded-*` headers are trusted. Empty = headers are ignored.
- The server port is published on the host via `SERVER_BIND` (default `127.0.0.1:8080`). Variant A needs no publishing; for B set it to the interface the proxy can reach.

## Host protection of the MCP SDK

The SDK rejects requests that arrive via loopback but carry a foreign `Host` header (protection against DNS rebinding). A reverse proxy on the same host that forwards to `127.0.0.1:8080` would be blocked by this. The server therefore switches the protection off as soon as `instance.trusted_proxies` is set. Anyone using a local proxy must therefore always enter `trusted_proxies` (e.g. `["127.0.0.1"]`).

## Limits against abuse

The server itself limits: requests are read within a minute (headers within ten seconds, `IdleTimeout` two minutes, headers at most 64 KB), so slow bodies cannot hold connections forever, and open streams are not affected. `/oauth/register` allows 20 requests a minute per address, the login steps 60, `/oauth/token` and `/oauth/revoke` 300, and clients that never completed a login are deleted an hour after they registered (only those count toward the cap of 5000 registrations). Reads and writes of logged-in users are limited per user. All of these keys are the client address, so `instance.trusted_proxies` must be right: without it every client behind your proxy shares the proxy's address and its allowance.

Your own proxy should add what it does best: a connection and request limit for `/oauth/` (nginx `limit_req_zone` and `limit_conn`), `client_body_timeout` and `client_header_timeout`, and HSTS. The bundled nginx template sets HSTS. `/readyz` is public and says only `ok` or `not ready`; if you do not want it reachable from outside, allow it for your monitoring only in the proxy.

## Health checks and stopping

- **`/healthz`** answers `ok` as long as the process runs.
- **`/readyz`** answers `ok` when the server can work: it reaches the database and is not about to stop. This is the address for a load balancer. It does **not** ask the embedding service: without that Atrium still answers, with full text search. A failing embedding service shows in `admin_health` (check `embedder`), and with notifications the event `health_changed` reports it.
- **Stopping.** When the server is told to stop (`docker compose stop`, SIGTERM), `/readyz` answers `not ready` at once. The server goes on answering for `instance.shutdown_delay` (default 0), then takes no new requests and gives open ones ten seconds. Behind a load balancer set the delay longer than it needs to notice, for example `10s` with a check every five seconds, and give the container enough time in the compose file: `stop_grace_period: 30s` (Docker kills it after 10 seconds otherwise).
- **Starting.** Migrations of the database run under a lock. A second process that starts at the same time waits until the first one is done.

These points do not make several servers on one database a supported setup yet; see the [roadmap](../ROADMAP.md).

## Separate database accounts

The server must not run as the database's superuser: a flaw in it, or anybody who gets hold of its connection string, could then switch off the triggers that freeze released skills, rewrite or delete audit entries, or change the schema. Atrium therefore uses two accounts:

| Account | Does | Cannot |
|---|---|---|
| `atrium_app` (the server, `database.url`) | Read and write the data, append to the audit log | Change the schema, create or drop tables, switch triggers off, alter or delete an audit entry, read the migration list |
| `atrium_migrate` (`database.migration_url`) | Owns the schema, runs the migrations at start, builds and drops the indexes on fields that admins of collections ask for, and rebuilds bloated tables and indexes when an instance admin asks for it (`admin_maintenance`) | Nothing else is run with it |

**With the compose setup nothing is left to do.** The service `db-init` runs `scripts/db-roles.sql` as the superuser before the server starts, creates the accounts with the passwords `APP_DB_PASSWORD` and `MIGRATE_DB_PASSWORD` from `.env`, and exits; the server gets `DATABASE_URL` (the first account) and `DATABASE_MIGRATION_URL` (the second) from the same file. The script changes nothing that is already right, so it is safe on every start. A new installation starts hardened from its first start. The superuser's password (`POSTGRES_PASSWORD`) is used only by `postgres`, `db-init` and the backup.

**Updating an installation that ran as the superuser:** add `APP_DB_PASSWORD` and `MIGRATE_DB_PASSWORD` to `.env` (compose refuses to start without them; use `openssl rand -hex 24`, letters and digits only) and run `docker compose up -d`. `db-init` converts the existing database; the data is not touched. Take a backup first, as before any update. Do not point `config.yaml` at the superuser again: `DATABASE_URL` and `DATABASE_MIGRATION_URL` from the environment are what the server uses, unless `database.url` is written out in your `config.yaml`.

**Without compose**, set up the accounts once, as a superuser, on the database (take a backup first; the script is safe to run again, also on an empty database):

```bash
psql -U <superuser> -d <database> -v ON_ERROR_STOP=1   -v app_password='...' -v migrate_password='...' < scripts/db-roles.sql
```

Then set `database.url` to `postgres://atrium_app:<app password>@<host>:5432/<database>` and `database.migration_url` (or the environment variable `DATABASE_MIGRATION_URL`) to `postgres://atrium_migrate:<migrate password>@<host>:5432/<database>`, and restart. At start the migrations run with the second account and the server then continues with the first. Tables, sequences and functions that later migrations create are usable by the server without further steps, those of an edition's own migrations included (they run right after the core's and keep their bookkeeping in `edition_goose_db_version`, which the server account may not touch either). Keep `atrium_migrate`'s password only where the server starts, and keep the superuser's out of the server's environment. The server logs a warning at start while it still runs as a superuser.

**Indexes on fields of collections** (see [Collections](collections.md#indexes)) change the schema, which only the owner may do. When an admin of a collection sets or removes one, a background task of the server connects with `atrium_migrate`, builds or drops that one index from a fixed statement (field name checked, ID of the collection), and closes the connection again. Between such requests the server holds no connection with this account. `atrium_migrate` is a database account, not a container: `db-init` still exits after it has set up the accounts, and nothing else has to run. Without `database.migration_url` the one account of the server does it.

The test suite can run the integration tests with the restricted account (`ATRIUM_TEST_RESTRICTED=1 go test -p 1 ./...`), to check that no code path needs more. The one test that tampers with the schema on purpose (switching triggers off) fails in that mode, which is the point.

## Audit log outside the database

The audit log lives in the table `audit_log`. With the separate database accounts the server can only append to it, but anybody who owns the database can still change it. Two settings under `audit:` in `config.yaml` deal with that and with its growth:

- **`audit.stdout: true`** writes every event as one JSON line to the standard output, as it is recorded: `{"log":"audit","time":"…","action":"store","user_id":"…","client":"claude","space_id":"…","document_id":"…","details":{…}}`. The application log goes to the standard error, so a collector (Docker's logging driver, Loki, Splunk, Elastic, a SIEM) can keep the two apart and store the audit lines where the server cannot change them. The lines carry the same information as the table: user and space as ids, no e-mail address, and events inside personal spaces without details. A transaction that is rolled back after the event was recorded leaves a line without a row. Off by default, because the lines contain metadata (who did what, when) that you then have to protect in the collector.
- **`audit.retention_days: N`** deletes entries older than N days from the table once a day (0 = keep for ever; at least 30). The server account may not delete from the table, so the deletion goes through a database function that refuses to touch anything younger than 30 days: a server that is taken over cannot erase the recent trail. Each purge is recorded as `audit_purge` with the number of entries and the age. Turn it on together with `audit.stdout`, if you need the history later.

## Icon

Clients show an icon next to the server. Atrium serves one without login at `/favicon.ico` and `/icon` and also names it in the server info (`icons`), so clients that read either find it. The built-in Atrium icon is used unless `instance.icon_file` points to an image (svg, png, ico, jpg or webp, up to 256 KB). Which of the two sources a client uses is up to the client; many only fetch the favicon of the domain. For that, the proxy must forward `/favicon.ico` to Atrium and not answer it itself, otherwise the favicon of the proxy's default site is shown.

## Requirements for every proxy

For MCP (Streamable HTTP/SSE) and OAuth to work:

1. Forward **all paths** to the server, in particular `/mcp`, `/oauth/*` and `/.well-known/oauth-*` (they must reach the server on the public HTTPS domain – do not redirect, do not cache).
2. **No buffering** of responses (SSE): nginx `proxy_buffering off`, Traefik/Caddy: the default is fine, with Caddy possibly `flush_interval -1`.
3. **Long read timeouts** (≥ 1 h) for open streams.
4. Set `Host`, `X-Forwarded-For`, `X-Forwarded-Proto`.
5. Request size at least `policy.max_document_bytes` + overhead (e.g. 2 MB). Only the one-time upload links of collection imports (`POST /import/...`) carry whole CSV files: allow `collections.max_upload_bytes` (100 MB by default) for that path alone, without request buffering if the proxy offers it ([collections.md](collections.md#imports)). Without it, imports still work through the chat, and an upload larger than the proxy allows is refused with 413.
6. HTTP/1.1 to the upstream, do not hard-code the `Connection` header to `upgrade`.

### nginx (existing instance, variant B)

Snippet for the `server` block of the domain; TLS/certificates stay as in the existing installation:

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;      # or host/container of the server
    proxy_http_version 1.1;
    proxy_set_header Host              $host;
    proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Connection        "";

    proxy_buffering    off;
    proxy_cache        off;
    proxy_read_timeout 3600s;
    client_max_body_size 2m;
}

# One-time upload links of collection imports carry a whole CSV file.
location /import/ {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host              $host;
    proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Connection        "";

    proxy_request_buffering off;
    proxy_read_timeout 600s;
    client_max_body_size 100m;             # collections.max_upload_bytes
}
```

The bundled nginx of variant A (`deploy/nginx/knowledge.conf.template`) has both blocks. More ready-made examples: `deploy/examples/traefik-labels.yml` (Traefik sets no body limit by default) and `deploy/examples/Caddyfile` (2 MB, 100 MB for `/import/`).

## Transport security and post-quantum readiness

Atrium speaks plain HTTP on port 8080 and expects TLS to end at the proxy or tunnel in front of it (variants A to C). What a recorded connection protects therefore depends on that component, not on Atrium.

- **Key exchange.** A recording made today could be decrypted later by a quantum computer if only a classical key exchange protected it. TLS 1.3 with a hybrid key exchange (X25519MLKEM768) closes that gap, and clients such as current browsers already offer it. The bundled nginx of variant A runs on OpenSSL 3.5, which lists X25519MLKEM768 among its defaults, so `deploy/nginx/knowledge.conf.template` sets no curve list and a client that offers it gets it. For your own nginx, Caddy or Traefik, use a release built on OpenSSL 3.5 or newer (nginx) or Go 1.24 or newer (Caddy, Traefik); do not pin an `ssl_ecdh_curve` list that leaves the hybrid out.
- **Check it.** With an OpenSSL 3.5 client: `openssl s_client -connect knowledge.example.com:443 -groups X25519MLKEM768 -brief </dev/null` prints `Negotiated TLS1.3 group: X25519MLKEM768` when the proxy supports it.
- **TLS 1.2** stays allowed for older clients but has no hybrid key exchange. Switch it off (`ssl_protocols TLSv1.3`) only when all your clients speak TLS 1.3.
- **Certificates.** Public certificate authorities issue RSA and ECDSA certificates only; certificates with post-quantum signatures are not available yet. This protects against impersonation, not against later decryption, and nothing in Atrium needs to change when they arrive.
- **Behind the proxy.** The connections to PostgreSQL and to the embedding services inside the Compose network are not encrypted. That is acceptable on one host. When they run on separate hosts, use TLS for them (`sslmode=verify-full` in `DATABASE_URL`, an `https` address for the embedding service) and a private network.

## Implementation decisions

- The Compose network has a fixed subnet (`172.30.0.0/24`) so that `trusted_proxies` is stable for the bundled nginx.
- `docker-compose.yml` contains `server`, `postgres`, `tei-embed` without a profile; `nginx` and `certbot` are under `profiles: ["proxy"]`.
- The server image has **no** dependency on nginx/certbot; `/readyz` and `admin_health` work in all variants. The certificate expiry check in `admin_health` is skipped if no bundled proxy is running (the certificate is then outside our control).
- `scripts/init-letsencrypt.sh` is only needed for variant A.
- The nginx configuration in the repo is a template (`deploy/nginx/knowledge.conf.template`) with `${DOMAIN}`, so no file has to be edited by hand.
