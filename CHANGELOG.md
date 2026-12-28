# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [0.7.2] - 2026-12-28

### Fixed

- Containers that were already removed when databasewatcher inspected them (for
  example short-lived `--rm` containers) logged an error on start and a warning
  on stop. This is now only logged at debug level. A removed container's
  database server is still disabled or deleted by its container name.

---

## [0.7.1] - 2026-12-18

### Fixed

- The reconnect delay overflowed after about 34 failed attempts and dropped to
  zero or below, so databasewatcher retried in a tight loop instead of waiting
  60 seconds between attempts.
- When Docker could not return the details of a running container during a
  reconcile, its database was treated as orphaned: backups were disabled, or the
  server was deleted with `DELETE_ON_STOP`. Orphan handling is now skipped until
  a reconcile can inspect every container.

---

## [0.7.0] - 2026-12-08

### Fixed

- **Backup configuration was recreated on every reconcile.** Databasement deletes
  every backup configuration whose `id` is missing from an update request, and
  databasewatcher never sent it. Every container start and every periodic
  reconcile (default: every 5 minutes) therefore deleted the server's backup
  configuration and created a new one, so its id kept changing and snapshots
  could fall out of retention. Updates now carry the existing backup id.
- `sqlite` servers now send their database file paths as `database_names`, as
  the API requires, instead of a database selection mode.

### Added

- Database types `mssql` (default port 1433) and `firebird` (default port 3050).
- Multiple storage volumes: `databasement.volume` accepts a comma-separated
  list and is sent as `volume_ids` (the single `volume_id` key is deprecated
  upstream).
- New labels: `databasement.excluded-tables` (mysql/postgres),
  `databasement.dump-format`, `databasement.dump-privileges`,
  `databasement.connection-database` (postgres) and `databasement.auth-source`
  (mongodb).
- Type-specific labels are validated locally against the database type.
- API calls answered with HTTP 429 (Databasement's API rate limit) are retried
  up to 3 times, honouring `Retry-After`.
- API calls time out after 30 seconds instead of potentially hanging forever.

### Changed

- Requires Databasement 1.9.3 or later (backup configurations are only kept by
  id on update since 1.9.3; `volume_ids` since 1.7.0).
- Go 1.27, `github.com/docker/docker` v28.5.2 (now using `container.Summary` /
  `container.InspectResponse`), all other dependencies updated.
- Docker image built with `golang:1.27-alpine` on `alpine:3.25`.
- GitHub Actions updated to their current major versions (Node 24 runtime).

---

## [0.6.0] - 2026-05-08

### Added

- **Health check endpoint** — databasewatcher now listens on `:8080` and exposes
  `GET /healthz`. The endpoint actively verifies both prerequisites the watcher
  requires:
  - Docker daemon is reachable via the mounted socket / `DOCKER_HOST`.
  - Databasement API responds without a 5xx error.

  Returns `200 OK` with `{"docker":"ok","databasement":"ok"}` when all checks
  pass, or `503 Service Unavailable` with per-check error details otherwise.

- **Docker image `HEALTHCHECK`** — the image now includes a built-in
  `HEALTHCHECK` instruction that polls `/healthz` every 30 seconds (5-second
  timeout, 10-second start period, 3 retries before marking the container
  unhealthy).

---

## [0.5.0] - 2026-04-26

### Added

- Dedicated retention policy tests covering `forever`, `days`, and invalid values.

---

## [0.4.0] - 2026-04-20

### Changed

- Removed credential cache. Username is now stored statically and used directly
  on the disable path.

---

## [0.3.0] - 2026-04-15

### Fixed

- Applied `gofmt` formatting fixes across the codebase.

---

## [0.2.0] - 2026-04-10

### Changed

- Renamed retention/GFS label keys for consistency.

---

## [0.1.0] - 2026-04-01

### Added

- Initial release.
