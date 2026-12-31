# Atrium Tablinum

Short: **Atrium**, the place where a company's knowledge comes together and stays. In a Roman house the atrium was the hall of meeting and the tablinum the room for the records, open to the atrium and yet ordered.

A self-hosted, vendor-neutral knowledge store for AI assistants (MCP). Knowledge is kept in spaces with roles, found through hybrid search (vector + full text) and secured with OAuth 2.1 using Google, Entra or a generic OIDC provider. A project of behringer24.

## Quick start (production)

1. `cp .env.example .env` and `cp config.example.yaml config.yaml`. A basic setup fills in only `.env`: `POSTGRES_PASSWORD`,
   `APP_DB_PASSWORD`, `MIGRATE_DB_PASSWORD`, `ATRIUM_BASE_URL`, `ATRIUM_ALLOWED_DOMAIN`, `ADMIN_EMAIL` and the Google credentials; `config.yaml` stays as it is unless you need other providers or settings.
2. Choose a deployment variant (details and proxy requirements in [docs/deployment.md](docs/deployment.md)):

| Variant | Steps |
|---|---|
| **A – bundled nginx + Let's Encrypt** | `DOMAIN` and `LETSENCRYPT_EMAIL` in `.env`, `instance.trusted_proxies: ["172.30.0.0/24"]`, then `sh scripts/init-letsencrypt.sh` |
| **B – existing reverse proxy** | `docker compose up -d`, set `SERVER_BIND` and `trusted_proxies` accordingly; examples in `deploy/examples/` |
| **C – tunnel/platform** | `docker compose up -d`, the tunnel points to `SERVER_BIND` |

3. Verify: `https://<domain>/healthz` and `/readyz`; for client setup see [docs/auth.md](docs/auth.md).

The first model load of `tei-embed` takes a few minutes; until then search uses full text only, and `admin_health` reports the check `embedder` as failing.

Releases and the prebuilt image from the GitHub Container Registry: [docs/release.md](docs/release.md).

Editions (Community and Pro, what each has): [docs/licensing.md](docs/licensing.md). Using a Pro licence: [docs/pro/pro-edition.md](docs/pro/pro-edition.md). Keeping collections up to date from other databases and computing new ones from them (Pro): [docs/pro/knowledge-pipelines.md](docs/pro/knowledge-pipelines.md). Building the Community edition yourself: [docs/release.md](docs/release.md#build-from-source-community).

Contributing: [CONTRIBUTING.md](CONTRIBUTING.md); contributions need the [Contributor License Agreement](CLA.md).

The embedding backend is selectable: your own TEI server, OpenAI and compatible services, or Amazon Bedrock. Settings, memory requirements and data protection: [docs/embedding.md](docs/embedding.md).

**Step-by-step installation guide** (host, DNS, identity provider, configuration, embeddings, checks, backups, updates, troubleshooting), as PDF too: [docs/user/00-installation.md](docs/user/00-installation.md). The quick start above is the short version.

**Why Atrium, and user guides** for every group of users (everyday use, authors, curators, space admins, instance admins), with FAQs and as PDF: start with [docs/user/00-why-atrium.md](docs/user/00-why-atrium.md) and, for new users, [docs/user/00-getting-started.md](docs/user/00-getting-started.md), index in [docs/user/README.md](docs/user/README.md).

Drafts, mandatory approval and review by curators: [docs/approval.md](docs/approval.md). Knowledge types (binding rule, documentation, recommendation, experience), responsible people, review dates and references to the originals: [docs/design/knowledge-metadata.md](docs/design/knowledge-metadata.md).

Sending an entry or a skill to a colleague's personal space, where the recipient reviews it (off by default): [docs/sharing.md](docs/sharing.md).

Notifications by mail and web hook (Slack and others) when a draft waits, was approved or returned, a health check changes, or a role or the instance admin right changes, and a daily report with the figures of the last 24 hours for instance admins, space admins and curators (off by default): [docs/design/notifications.md](docs/design/notifications.md) and the [instance admin guide](docs/user/05-instance-admin.md#notifications).

Collections of structured records (partners, products, contracts, inventory) next to the entries, with typed fields, keys, exact filters, counts and sums, CSV imports through the chat or a one-time upload link, exports as CSV, JSON or ZIP through a one-time download link, and schema changes that migrate the records after a dry run: [docs/collections.md](docs/collections.md). Relations link records, collections and entries with a type (a contact of a customer, an entry that describes a product), read from both ends and visible only to those who may read both: [docs/relations.md](docs/relations.md).

Company-wide skills (approved working instructions for assistants) with their own review and immutable versions: [docs/skills.md](docs/skills.md). Two skills for filing sources and checking spaces ship with Atrium, to be installed and reviewed by each organisation: [skills/README.md](skills/README.md).

## Development

```bash
docker compose -f docker-compose.dev.yml up -d
ATRIUM_TEST_DATABASE_URL=postgres://knowledge:knowledge@localhost:5432/knowledge go test ./...
go run ./cmd/server -config config.yaml
```

The development compose file has its own project name (`atriumdev`), so it can run next to a production stack on the same machine without touching it.

The data model after the latest migration (all tables with columns, keys, constraints, indexes, triggers, relationships and what each table is for) is an interactive page: [docs/data-model.html](docs/data-model.html). Open it in a browser from a checkout; GitHub shows HTML files as source only. It needs no network access. A migration that changes the schema updates the page in the same change; `node tools/docs/check-data-model.mjs` compares the page with the migrations and names every difference.

## Backup

`scripts/backup.sh` creates a compressed `pg_dump` and removes old dumps. Daily via cron:

```
15 3 * * * cd /opt/atrium-tablinum && sh scripts/backup.sh
```

Restore: `gunzip -c backups/atrium-tablinum-….sql.gz | docker compose exec -T postgres psql -U knowledge -d knowledge` into an empty database. Embeddings are included in the dump; a model change, however, requires reindexing.

The dump also contains personal spaces. Protect its storage and access accordingly.

## Security

Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md). What an instance admin does in an incident is in [docs/incident.md](docs/incident.md).

## License

Atrium Tablinum is licensed under the [Elastic License 2.0](LICENSE), see also [NOTICE](NOTICE). This is source-available software, not an open source license in the sense of the OSI. The container image carries these two files and the license and notice files of the open source components it contains in `/licenses`. The Community edition is for up to 8 active user accounts; for more, see [Editions](docs/licensing.md).
