# Changelog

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
