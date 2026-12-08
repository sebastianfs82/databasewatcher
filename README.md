# databasewatcher

A lightweight Go daemon that watches Docker events and automatically registers
database containers as servers in [Databasement](https://github.com/David-Crty/databasement),
including optional backup schedule configuration — all driven by Docker labels.

---

## How it works

1. On startup, databasewatcher reconciles all currently running containers that
   carry the `databasement.enabled=true` label, then disables any managed
   Databasement servers whose container is no longer running (or deletes them
   when `DELETE_ON_STOP=true`).
2. When a container **starts**, its labels are read and the corresponding
   database server is created (or updated, and re-enabled) in Databasement via
   the REST API.
3. When a container **stops or dies**, the managed server is **disabled**
   (`backups_enabled=false`) by default. Set `DELETE_ON_STOP=true` to delete
   instead.

The `managed_by` field is set to `"databasewatcher"` on every server databasewatcher
creates so it never touches manually managed servers.

---

## Quick start

```yaml
# docker-compose.yml
services:
  databasewatcher:
    image: ghcr.io/sebastianfs82/databasewatcher:latest
    environment:
      DATABASEMENT_URL: https://databasement.example.com
      DATABASEMENT_API_KEY: ${DATABASEMENT_API_KEY}
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
    restart: unless-stopped

  db:
    image: mysql:8
    environment:
      MYSQL_ROOT_PASSWORD: secret
    labels:
      databasement.enabled: "true"
      databasement.type: mysql
      databasement.username: root
      databasement.password: secret
      databasement.schedule: Daily
      databasement.volume: s3-backups
```

Generate a Sanctum API token in the Databasement UI under **Settings → API Tokens**
and export it as `DATABASEMENT_API_KEY` before running `docker compose up`.

---

## Label reference

| Label | Required | Default | Description |
| --- | --- | --- | --- |
| `databasement.enabled` | ✓ | — | Must be `"true"` to activate |
| `databasement.type` | ✓ | — | `mysql` · `postgres` · `mongodb` · `redis` · `sqlite` · `mssql` · `firebird` |
| `databasement.name` | | container name | Name shown in Databasement. Defaults to the container name if not set |
| `databasement.host` | | container name | Hostname / IP Databasement uses to reach the database. Defaults to the container name, which resolves automatically when Databasement and the database share a Docker network |
| `databasement.port` | | type default | Port number. Defaults to the standard port for the database type: `mysql` → 3306, `postgres` → 5432, `mongodb` → 27017, `redis` → 6379, `mssql` → 1433, `firebird` → 3050, `sqlite` → 0 |
| `databasement.username` | | — | Database username. Required for `mysql`, `postgres`, `mssql` and `firebird`; optional for `mongodb` and `redis`; not used by `sqlite` |
| `databasement.password` | | — | Database password. Optional — omit for unauthenticated setups |
| `databasement.description` | | `"Managed by databasewatcher. Do not touch, changes will be overwritten!"` | Free-text description shown in Databasement |
| `databasement.dump-flags` | | — | Extra flags passed to the dump command |
| `databasement.schedule` | ✓ | — | Name of an existing Databasement backup schedule |
| `databasement.volume` | ✓ | — | Name of an existing Databasement storage volume, or a comma-separated list of names to write every backup to several volumes (e.g. `local,s3-backups`) |
| `databasement.path` | | — | Backup storage path within the volume |
| `databasement.databases` | | `all` | `all` · comma-separated list · glob pattern. For `sqlite` and `firebird` it is **required** and holds the comma-separated database file path(s). Not supported for `redis`, which always backs up the whole instance |
| `databasement.excluded-tables` | | — | `mysql` / `postgres` only. Comma-separated table names to leave out of the dump (letters, digits, `_` and `$`) |
| `databasement.dump-format` | | `plain` | `postgres` only. `plain` (SQL) or `custom` (`pg_dump` custom format, restored with `pg_restore`) |
| `databasement.dump-privileges` | | `false` | `postgres` only. `true` also backs up ownership and privileges |
| `databasement.connection-database` | | — | `postgres` only. Database to connect to when it is not `postgres` |
| `databasement.auth-source` | | — | `mongodb` only. Authentication database (e.g. `admin`) |
| `databasement.retention-policy` | | `forever` | `forever` · `days` · `gfs` |
| `databasement.retention-days` | | — | Number of days (requires `retention-policy: days`) |
| `databasement.retention-gfs-daily` | | — | Daily snapshots to keep (requires `retention-policy: gfs`) |
| `databasement.retention-gfs-weekly` | | — | Weekly snapshots to keep (requires `retention-policy: gfs`) |
| `databasement.retention-gfs-monthly` | | — | Monthly snapshots to keep (requires `retention-policy: gfs`) |

A backup configuration is created for every registered server — **`databasement.enabled`, `databasement.type`, `databasement.schedule`,
and `databasement.volume` are required**.

Type-specific labels set on a container of another type are rejected with a clear
error in the log. Because labels are the source of truth, removing a label resets
the matching setting in Databasement to its default on the next reconcile.

**Compatibility:** databasewatcher 0.7.0 requires Databasement **1.9.3 or later**
(`volume_ids` since 1.7.0; backup configurations kept by id on update since 1.9.3).

---

## Environment variables

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `DATABASEMENT_URL` | ✓ | — | Base URL of your Databasement instance (no trailing slash) |
| `DATABASEMENT_API_KEY` | ✓ | — | Sanctum API token |
| `DELETE_ON_STOP` | | `false` | Delete the server when its container stops (default: disable it instead) |
| `LOG_LEVEL` | | `info` | `debug` · `info` · `warn` · `error` |
| `DOCKER_HOST` | | default socket | Override the Docker socket path |
| `RECONCILE_INTERVAL` | | `5m` | How often a full reconciliation is run (e.g. `1m`, `10m`, `0` to disable) |

---

## Health check

databasewatcher exposes a health endpoint on port **8080**:

```text
GET http://localhost:8080/healthz
```

The endpoint actively verifies both prerequisites the watcher requires:

| Check | What is tested |
| --- | --- |
| **docker** | Docker daemon is reachable via the mounted socket / `DOCKER_HOST` |
| **databasement** | Databasement API responds without a 5xx error |

**200 OK** — both checks pass:

```json
{"docker":"ok","databasement":"ok"}
```

**503 Service Unavailable** — one or more checks fail (error message included):

```json
{"docker":"dial unix /var/run/docker.sock: no such file or directory","databasement":"ok"}
```

The Docker image has a corresponding `HEALTHCHECK` instruction that polls this endpoint every 30 seconds (5-second timeout, 10-second start period, 3 retries).

To expose the port in your compose file:

```yaml
services:
  databasewatcher:
    image: ghcr.io/sebastianfs82/databasewatcher:latest
    ports:
      - "8080:8080"   # optional — only needed if you want to reach /healthz from outside the stack
    environment:
      DATABASEMENT_URL: https://databasement.example.com
      DATABASEMENT_API_KEY: ${DATABASEMENT_API_KEY}
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
    restart: unless-stopped
```

---

## Building locally

```sh
go build -o databasewatcher ./cmd/databasewatcher
```

Or with Docker:

```sh
docker build -t databasewatcher .
```

---

## License

[MIT](LICENSE)
