# Changelog

## Unreleased

- Update `go.laravel.com` to v0.4.0. Existing OpenSearch settings and indexes need no changes.
- Verify conditional filters with `WhereEqIf` and primary key tie-breaking when `Latest()` and `Oldest()` sort by `created_at`.

## v0.1.1

This release prevents accidental deletion across multiple indexes behind a shared alias. Existing driver-managed indexes need no rebuild for this release.

- Require Go 1.27.1 or later to include the [concurrent SQL row closing fix](https://github.com/golang/go/commit/843a92e3b643e8fc3e4a89f65677558cf945e839). Give each benchmark worker its own Laravel database context and reserve time for index cleanup before the test deadline.
- Check the target before `search:flush`, `search:import --fresh`, mapping updates and live index settings changes. Flushing a shared alias could previously clear multiple indexes. Maintenance now requires permission to read alias metadata and targets a single verified backing index.
- Stop a flush or rebuild when shard verification is incomplete. Report version conflicts and incomplete deletions.
- Reject repeated `index.` prefixes and keep nested settings isolated across configuration reads and resolver calls.
- Reject early termination and invalid totals when pagination requires an exact hit count.
- Document how to remove stale documents after bulk changes and how to reproduce the v0.1.0 benchmarks.

## v0.1.0

First release of the OpenSearch driver for Laravel for Go.

### Search

- Register the engine with `opensearch.New()` and use Laravel's `search.Query[T]` builder.
- Search weighted text fields, filter by exact values or ranges, and sort results with a primary key tie-breaker.
- Use `CursorPaginate` to page through large result sets and `Raw` for OpenSearch aggregations.

### Indexing

- Import existing database rows in batches and synchronize model changes through Laravel's search engine.
- Generate strict mappings from model tags. Check each bulk result and retry fully blocked batches.
- Rebuild an index with `opensearch:reindex`. The driver verifies document counts and primary shard sequence numbers before switching the alias. It retains the previous index for inspection.

### Configuration

- Configure the connection and index settings through environment variables, package options or a per-operation `Config.Resolve` callback.
- Read and update live index and cluster settings. Changes to the primary shard count require a rebuild.

### Compatibility

The module requires Go 1.27 and uses `go.laravel.com` v0.3.0. Integration tests ran against OpenSearch 2.19.8. This version supports text search only. Cursor pagination reads the live index, so changes between requests can affect later pages.
