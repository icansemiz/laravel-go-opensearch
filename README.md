# OpenSearch for Laravel Go

[![Tests](https://github.com/icansemiz/laravel-go-opensearch/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/icansemiz/laravel-go-opensearch/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/icansemiz/laravel-go-opensearch.svg)](https://pkg.go.dev/github.com/icansemiz/laravel-go-opensearch)
[![Go 1.27.1+](https://img.shields.io/badge/Go-1.27.1%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE.md)
[![Statement coverage on main](https://raw.githubusercontent.com/icansemiz/laravel-go-opensearch/badges/coverage.svg)](#tests)

A community-maintained OpenSearch driver for [Laravel for Go](https://github.com/laravel/go). It implements the `search.Engine` interface in [`go.laravel.com`](https://github.com/laravel/go-framework), so you can use Laravel's [search API](https://laravel.com/go/docs/search) to query your models with `search.Query[T]`.

Import existing rows in batches, keep the index in sync with model changes, and page through results with a cursor. You can rebuild an index while searches continue through its alias.

[Quick start](#quick-start) · [Configuration](#configuration) · [Index management](#index-management) · [Benchmarks](#one-million-synthetic-products) · [Changelog](CHANGELOG.md) · [Contributing](CONTRIBUTING.md)

## Install

Run this command from the directory containing your application's `go.mod` to install the latest tagged release.

```sh
go get github.com/icansemiz/laravel-go-opensearch@v0.1.1
```

Use Go 1.27.1 or later. The `main` branch requires `go.laravel.com` v0.4.0. The v0.1.1 tag declares v0.3.0 in [its go.mod](https://github.com/icansemiz/laravel-go-opensearch/blob/v0.1.1/go.mod). If your application uses v0.3.0, review the [Laravel upgrade guide](https://github.com/laravel/go-framework/blob/v0.4.0/docs/upgrade.md#v0-4-0) before switching to `main`.

We tested with OpenSearch 2.19.8. The driver supports text search. Semantic search, hybrid search and models with `SearchEmbeddingDimensions` are unsupported.

See the [v0.1.1 changelog](CHANGELOG.md#v011) for the full list of fixes. To try a local checkout, follow the [workspace instructions](CONTRIBUTING.md#use-a-local-checkout-in-an-application).

## Quick start

### 1. Choose searchable fields

Add search tags to an existing model. This example assumes a `products` table with the corresponding columns.

```go
package models

type Product struct {
    ID       int64  `json:"id"`
    Name     string `json:"name" search:"text,weight=3,filterable,sortable"`
    Category string `json:"category" search:"filterable"`
    Price    int64  `json:"price" search:"filterable,sortable"`
    Active   bool   `json:"active" search:"filterable"`
}
```

Laravel sends the primary key and tagged fields to the engine. A model can also supply a custom document through `SearchDocument`.

### 2. Register the package

Import `"github.com/icansemiz/laravel-go-opensearch"` in `bootstrap/app.go`. Add these entries to your existing `laravel.Options`, keeping any other packages and models.

```go
Packages:   []laravel.Package{opensearch.New()},
Searchable: []any{models.Product{}},
```

### 3. Configure the application

Add the following settings to `.env`. Use a different prefix for each application and environment that shares the cluster.

```dotenv
SEARCH_ENGINE=opensearch
SEARCH_PREFIX=shop_dev_
OPENSEARCH_HOST=http://127.0.0.1:9200
```

### 4. Index existing rows

```sh
go run . search:index Product
go run . search:import Product
```

The first write also creates a missing index. Laravel syncs individual model changes after commit. Enable `SEARCH_QUEUE=true` with a running Laravel worker to queue synchronization. For bulk writes that bypass model events, see [Synchronizing bulk changes](#synchronizing-bulk-changes).

### 5. Query the model

In a handler, import `"go.laravel.com/search"` and pass the request as the context.

```go
products, err := search.Query[models.Product]("red app").
    WhereEq("active", true).
    WhereGe("price", 10).
    OrderBy("price").
    Paginate(r, r.Page(20))
if err != nil {
    return web.Fail(err)
}
return web.JSON(products)
```

With Laravel for Go v0.4.0, use `WhereEqIf(category != "", "category", category)` to apply an optional category filter. The first argument controls whether to add the filter, so `WhereEqIf(true, "active", false)` finds inactive products. To sort by date with `Latest()` or `Oldest()`, add a `created_at` column tagged `search:"sortable"` to your model.

Use `Get(r)`, `First(r)` or `Keys(r)` for other result shapes. Laravel loads the matching models from the database in the order returned by OpenSearch.

## Configuration

| Setting | Default | Purpose |
| --- | --- | --- |
| `OPENSEARCH_HOST` | `http://localhost:9200` | HTTP or HTTPS base URL, optionally with a proxy path |
| `OPENSEARCH_USERNAME` | empty | Basic authentication username |
| `OPENSEARCH_PASSWORD` | empty | Basic authentication password |
| `OPENSEARCH_TIMEOUT` | `30s` | Per-request Go duration |
| `OPENSEARCH_SHARDS` | server default | Primary shards on creation or rebuild |
| `OPENSEARCH_REPLICAS` | server default | Replica count, including zero |
| `OPENSEARCH_REFRESH_INTERVAL` | server default | Index refresh interval, for example `1s` |
| `OPENSEARCH_REFRESH` | `false` | Bulk write visibility, one of `false`, `wait_for` or `true` |

Supply both credentials or leave both empty. Use HTTPS for authenticated connections. URLs containing credentials, query strings or fragments are rejected.

The default refresh policy allows a delay between writes and searches. Use `wait_for` when the next search needs to see the write, or `true` to force a refresh for tests. See [OpenSearch bulk refresh policies](https://docs.opensearch.org/2.19/api-reference/document-apis/bulk/).

To override settings after the environment is read, pass a callback to `New`. For example, a custom `http.RoundTripper` can trust a private CA or sign requests.

```go
opensearch.New(func(cfg *opensearch.Config) {
    cfg.Timeout = 15 * time.Second
    cfg.Transport = transport
})
```

### Settings managed by an application or admin panel

All `OPENSEARCH_*` environment variables are optional. Set defaults in `New` or load overrides per operation with `Config.Resolve`. The resolver receives the Laravel context, the full index name (including `SEARCH_PREFIX`), and a private copy of the defaults. It can replace the host, credentials, timeout, transport, write refresh policy and native index settings. Use a trusted source for the destination and credentials.

For example, an application can store desired settings as JSON in a `search_settings` table with a unique `index_name` and a `settings` text column. The application owns the table and decides who can edit each setting. This example imports `context`, `encoding/json/v2`, `errors`, `go.laravel.com/db` and the package.

```go
opensearch.New(func(cfg *opensearch.Config) {
    cfg.Settings = opensearch.Settings{
        "number_of_shards":   1,
        "number_of_replicas": 0,
        "refresh_interval":   "1s",
        "max_result_window":  10000,
    }
    cfg.Resolve = func(ctx context.Context, index string, cfg *opensearch.Config) error {
        if index == "" {
            return nil // Cluster settings use the shared connection.
        }
        raw, err := db.Table("search_settings").
            WhereEq("index_name", index).Value[string](ctx, "settings")
        var missing *db.NotFoundError
        if errors.As(err, &missing) {
            return nil
        }
        if err != nil {
            return err
        }
        return json.Unmarshal([]byte(raw), &cfg.Settings)
    }
})
```

For a busy application, cache this lookup and invalidate it in all processes when your admin panel saves changes. A rebuild resolves its configuration once. Ordinary searches pick up changes on the next operation. Laravel owns the engine selection, prefix and queue configuration at application startup.

Access the engine from an authorized handler, job or command with `engine := opensearch.From(ctx)`. Use a server-selected index name such as `shop_dev_products`.

| Go API | Purpose |
| --- | --- |
| `engine.Configuration(ctx, name)` | Read desired configuration with a password-presence flag and no connection password |
| `engine.IndexSettings(ctx, name)` | Inspect live explicit settings, including server-generated metadata |
| `engine.UpdateIndexSettings(ctx, name, patch)` | Apply dynamic settings immediately. A nil value resets a setting |
| `opensearch.Reindex(ctx, "Product")` | Read desired settings, build a replacement and switch the alias |
| `engine.ClusterSettings(ctx)` | Inspect persistent, transient and default cluster settings |
| `engine.UpdateClusterSettings(ctx, patch)` | Explicitly patch persistent or transient settings across the entire cluster |

```go
err := engine.UpdateIndexSettings(ctx, "shop_dev_products", opensearch.Settings{
    "number_of_replicas": 1,
    "refresh_interval":   "5s",
})
```

Persist desired values for future rebuilds in your application too. Send only the edited settings. Never replay a GET response as a patch. `Config.Settings` accepts native creation settings, including nested analysis definitions. Use `number_of_replicas` or `index.number_of_replicas` for a given setting. Specify each setting once. Known static changes such as primary shard count return `opensearch.ErrReindexRequired` from the update method. Save the new value and run a rebuild. The server validates additional version-specific [index settings](https://docs.opensearch.org/2.19/install-and-configure/configuring-opensearch/index-settings/).

No routes or admin privileges are installed. Allow-list editable fields and authorize cluster operations separately. Keep privileged connections on the server. Give the admin panel only the values it needs. Some [cluster settings](https://docs.opensearch.org/2.19/api-reference/cluster-api/cluster-settings/) require node configuration and a restart.

## Search behavior

- `text`, `prefix` and `fulltext` use [multi-match boolean prefix queries](https://docs.opensearch.org/2.19/query-dsl/full-text/multi-match/#boolean-prefix). All terms must match within a field, with the final term treated as a prefix. `weight=N` boosts the field. Blank queries list all documents that pass the filters.
- All eight Laravel comparison and list filters are supported. Use `WhereEq("category", nil)` or `WhereNe("category", nil)` for nullable fields. Negative comparisons exclude missing values. Empty `WhereIn` matches nothing and empty `WhereNotIn` matches everything.
- The default order is relevance, followed by descending primary key for ties. Explicit sorts replace relevance. Pagination uses `from` and `size` and is subject to the index's result window. `Paginate` requests an exact count. Keep `track_total_hits` enabled and avoid `terminate_after` when paginating.
- Searchable text that also supports filtering or sorting has a case-sensitive `.keyword` subfield. Other strings use `keyword`, integers and Unix timestamps use signed `long`, floats use `double`, and booleans use `boolean`.
- Laravel's [search guide](https://laravel.com/go/docs/search) covers model scopes, searchable documents, queues and model events.

### Deep pagination

Use `CursorPaginate` to move forward beyond the standard result window. Pass an empty cursor initially, then send the previous page's `Next` with the same query and sort. Stop when `Next` is empty.

```go
query := search.Query[models.Product]("apple").WhereEq("active", true).OrderBy("price")
page, err := opensearch.CursorPaginate(r, query, 50, cursor)
if err != nil {
    return web.Fail(err)
}
return web.JSON(page)
```

The cursor contains the last hit's exact sort values. The driver appends the primary key for ties and requests one extra hit to determine whether there is another page. Keep page size between 1 and 9,999 and below the index result window. The helper owns `from`, `size`, `sort` and `search_after`. [Live search_after](https://docs.opensearch.org/2.19/search-plugins/searching-data/paginate/) reflects changes between requests. Apply the same access filters on every request, even when the caller provides a cursor.

### Aggregations and native options

Use `Options` to provide top-level OpenSearch request fields and `Raw` for the engine response. The driver disables `_source` by default. A missing index yields a nil raw response.

```go
raw, err := search.Query[models.Product]("apple").
    WhereEq("active", true).
    Options(map[string]any{
        "size": 0,
        "aggs": map[string]any{
            "categories": map[string]any{
                "terms": map[string]any{"field": "category"},
            },
        },
    }).Raw(r)
```

Only pass trusted options. Overriding `query` replaces the generated query, including all filters and tenant constraints.

## Index management

The final index name includes `SEARCH_PREFIX`. Use 1–236 lowercase ASCII letters, digits, dots, underscores or hyphens, starting with a letter or digit. The generation suffix uses 19 additional bytes. The driver rejects wildcard expressions and multiple index names.

| Command | Effect |
| --- | --- |
| `search:index Product` | Creates a managed index or syncs mappings, configured replicas and refresh interval |
| `opensearch:reindex Product` | Builds a replacement and switches the alias |
| `search:import Product` | Upserts eligible rows in batches of 500 and leaves stale documents in place |
| `search:import Product --fresh` | Clears all documents before importing eligible rows. Search results can be empty or incomplete during the import |
| `search:flush Product` | Removes every document and retains the mapping |
| `search:delete-index Product` | Drops the index and its mapping |

Run `search:index` and reimport after adding fields. For [incompatible mapping changes](https://docs.opensearch.org/2.19/api-reference/index-apis/put-mapping/), create and populate a new index before switching traffic. Keep a dedicated index for each model.

### Choosing an index for maintenance

Use `GET /shop_dev_products/_alias` to check the target. A managed alias points to one index named `shop_dev_products-v-<16 hex digits>` with `is_write_index` set to `true`. Keep that index dedicated to the alias.

Since v0.1.1, the driver checks the target before updating mappings or live index settings, flushing, or running a fresh import. It accepts a concrete index without aliases or a single managed alias. It refuses shared, filtered and external aliases. These operations need permission to read alias metadata and perform the requested operation on the backing index. Schedule maintenance operations one at a time for each index.

### Synchronizing bulk changes

A normal import sends the rows that currently match `SearchIndexed`. It cannot discover rows that were deleted or stopped matching the scope.

- For bulk inserts or updates, call `search.Sync` with the affected models or a query that still finds all affected keys.
- For bulk deletes, save the primary keys before deleting and pass models with those keys to `search.Sync` after the database commit. Laravel re-reads each row and removes missing or excluded keys from OpenSearch.
- If the keys are unknown, use `opensearch:reindex Product` on a managed alias. Use `search:import Product --fresh` only when it is safe to clear the target first.

For example, capture the product IDs in `deletedIDs` (an `[]int64`) before a bulk delete. After the transaction commits, use the application context to sync those keys.

```go
deleted := make([]models.Product, len(deletedIDs))
for i, id := range deletedIDs {
    deleted[i] = models.Product{ID: id}
}
if err := search.Sync(ctx, deleted); err != nil {
    return err
}
```

With `SEARCH_QUEUE=true`, the worker applies these changes asynchronously. See [Laravel's guide to writes that skip model events](https://laravel.com/go/docs/search#writes-that-skip-model-events).

### Rebuild while serving searches

New indexes use a stable write alias such as `shop_dev_products` pointing to one generated index. Run `go run . opensearch:reindex Product` to change shards, apply incompatible mappings or rebuild from the database while keeping search available. In an admin panel, schedule the equivalent `opensearch.Reindex(ctx, "Product")` in a background job.

1. The driver snapshots primary shard sequence numbers and creates a separate generation using the current settings and model tags.
2. Laravel imports the model synchronously in batches of 500, respecting `SearchIndexed` and `SearchDocument`. The driver refreshes the new index and verifies its document count.
3. It briefly blocks writes on the old generation, checks for concurrent writes, then makes an [atomic alias change](https://docs.opensearch.org/2.19/api-reference/index-apis/alias/). Reads remain available. Fully blocked bulk requests retry briefly.
4. It restores the old write setting and reports both physical index names. Check the new index, then use `search:delete-index <previous-physical-name>` to reclaim disk space. Budget for both copies. The retained index stops receiving updates after the switch.

If the live index changes during import, the rebuild aborts and keeps the original alias. For busy catalogs use `SEARCH_QUEUE=true` with a durable queue. Pause the relevant queue with `queue:pause`, wait for in-flight syncs to finish, rebuild once, then use `queue:continue` even if the command fails. Queued syncs re-read the database. Run one rebuild per index at a time. If the alias response is lost, inspect the alias before deleting anything. After a hard process kill during cutover, check the old generation's `index.blocks.write` setting.

The command requires an existing managed alias and permissions for index creation, stats, settings, write blocks and aliases. It refuses to delete or convert a legacy concrete index in place. To migrate one, prepare a separate application configuration with a new prefix, create and populate its indexes, then switch the application to that prefix.

## Contributing

See the [contribution guide](CONTRIBUTING.md) for local setup, checks and pull requests.

The module has one public import path, `github.com/icansemiz/laravel-go-opensearch`. Application code uses the root package. Each internal package owns its implementation and tests.

| Location | Responsibility |
| --- | --- |
| [Root package](.) | Laravel registration, engine methods, configuration, pagination and the reindex command |
| [internal/query](internal/query) | Query translation, filters, sorting, hit parsing and cursor tokens |
| [internal/bulk](internal/bulk) | NDJSON encoding, per-document results and retries for blocked batches |
| [internal/indices](internal/indices) | Mappings, index generations, alias swaps and shard checks |
| [internal/client](internal/client) | HTTP requests, index name validation and OpenSearch errors |
| [internal/testapp](internal/testapp) | Shared Laravel test application, product model and SQLite schema |
| [integration](integration) | Tests and benchmarks that use a running OpenSearch service |

For example, after changing a filter, run `go test ./internal/query` to check the generated queries, then `go test ./...` to check the Laravel integration with HTTP fakes.

## Tests

CI requires 100% statement coverage from the default test suite. The badge shows the latest measurement on `main`. To reproduce the check, run these commands from the module root.

```sh
go test -race -count=1 -coverprofile=coverage.out ./...
awk -f .github/scripts/coverage.awk coverage.out
go vet -tags=integration,benchmark ./...
```

The default suite uses SQLite in memory and Laravel HTTP fakes. To exercise a running local OpenSearch service, run the integration suite.

```sh
OPENSEARCH_TEST_URL=http://127.0.0.1:9200 go test -tags=integration -race -count=1 -coverpkg=./... -coverprofile=coverage.out ./...
go tool cover -func=coverage.out
```

Each integration test checks that its random `laravel_go_test_<random>_products` name is unused and removes the indexes it creates. The shared-alias test creates two temporary indexes and checks that both keep their documents. Set `OPENSEARCH_TEST_USERNAME` and `OPENSEARCH_TEST_PASSWORD` when required.

## One million synthetic products

With the v0.1.0 driver on a single local OpenSearch node, importing one million synthetic products took **50.30 seconds** (median of three runs). Across those imports the driver indexed **19,919 products/s**. With 100 concurrent workers, the driver completed **30,000 searches with zero failures** at **1,793 queries/s** across three rounds.

| Workload | Measured calls | p50 | p95 | p99 |
| --- | ---: | ---: | ---: | ---: |
| Sequential | 3 × 100 | 8.02 ms | 14.16 ms | 17.02 ms |
| 100 workers | 3 × 10,000 | 50.37 ms | 77.03 ms | 88.96 ms |

Each latency value is the median of three per-round percentiles. Each `Get` call searches a brand and prefix with two filters and loads 20 models from in-memory SQLite. The test uses a fixed set of 100 queries and excludes application HTTP handling. These measurements describe this workload and do not establish a production capacity limit.

[See the environment, individual runs and test output](benchmarks/2026-12-15.md). Run these opt-in tests separately on a local service with spare capacity. Each creates and removes its own temporary index. Use a patched Go toolchain even when reproducing the original v0.1.0 run.

```sh
OPENSEARCH_TEST_URL=http://127.0.0.1:9200 go test -tags=benchmark -run '^TestMillionProducts$' -count=1 -timeout=30m -v ./integration
OPENSEARCH_TEST_URL=http://127.0.0.1:9200 go test -tags=benchmark -run '^TestMillionProductsConcurrent$' -count=1 -timeout=30m -v ./integration
```

## Acknowledgments

[OpenAI Codex](https://openai.com/codex/) helped implement the driver, write tests, and prepare the documentation.

## License

[MIT](LICENSE.md)
