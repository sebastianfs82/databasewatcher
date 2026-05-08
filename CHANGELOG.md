# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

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
