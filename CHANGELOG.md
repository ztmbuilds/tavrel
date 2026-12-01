# Changelog

All notable changes to Tavrel are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html). While Tavrel is on 0.x, breaking changes may land in minor releases.

## [Unreleased]

## [0.2.0] - 2026-12-01

### Added

- The trace view realigns spans recorded on different hosts' clocks to their parent's timeline, using the `host.id`, `host.ip`, or `host.name` resource attribute to group clock domains. Adjusted spans show their clock domain, shift, and reason in the span panel, and the trace header reports how many were adjusted.

### Changed

- **Breaking:** `DB_PATH` and `TASK_QUEUE_SIZE` are no longer configurable. The database always lives at `data/store.db` relative to the working directory (`/data/store.db` in the container), and the ingest queue is fixed at 256 pending OTLP requests.
- Log search uses an FTS5 trigram index for terms of three or more characters, with a `LIKE` fallback for shorter terms; string log bodies are stored as plain text instead of JSON-encoded strings.

### Fixed

- Retention deletes orphaned logs even when no trace expires, and keeps logs attached to a live trace until that trace is deleted.
- Unreferenced resources are pruned after a one-hour grace period from their last resolve.
- Log records whose attributes or body cannot be encoded are skipped instead of aborting the batch; the number dropped is logged.

## [0.1.0] - 2026-11-23

Initial public release.
