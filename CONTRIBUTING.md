# Contributing to Laravel Go OpenSearch

Start with the [package layout](README.md#contributing) to find the code and tests for a change. The public API lives in the root package. Keep implementation details under `internal/`.

## Set up the module

Install Go 1.27.1 or later and clone your fork. CI uses the latest available Go 1.27 patch. Run the following commands in the directory containing this module's `go.mod`.

```sh
go mod download
go test ./...
```

The default suite uses in-memory SQLite and Laravel HTTP fakes. You can work on queries, mappings and bulk operations without running OpenSearch.

## Use a local checkout in an application

For a Laravel application and a package checkout in sibling directories, run the following command from the application root.

```sh
go work init . ../laravel-go-opensearch
```

If the application already uses a Go workspace, run `go work use . ../laravel-go-opensearch` instead. Keep the application import path as `github.com/icansemiz/laravel-go-opensearch`. Use `GOWORK=off go test ./...` in the package directory to verify that the module also works on its own.

## Develop and test a change

Add a regression test for a bug or a focused example for new behavior. Put tests beside the code they exercise. For changes to the public API, include a test in `package opensearch_test` that calls it as an application would.

For example, run `go test ./internal/query` while working on filters. Before opening a pull request, format the Go files you changed with `gofmt -w` and run the [CI checks](.github/workflows/test.yml) from the module root.

```sh
go mod verify
go mod tidy -diff
test -z "$(gofmt -l .)"
go vet -tags=integration,benchmark ./...
go test -race -count=1 -coverprofile=coverage.out ./...
awk -f .github/scripts/coverage.awk coverage.out
```

The check fails on any uncovered statement, even when rounding would display 100%. Run `go tool cover -html=coverage.out` to see missed code. Only pushes to `main` can publish the measured percentage to the `badges` branch.

[Dependabot](.github/dependabot.yml) checks Go modules and GitHub Actions weekly. Review its pull requests and the CI results before merging.

## Test against OpenSearch

For changes to requests, mappings or alias handling, exercise the affected path against a local test service. The integration suite creates uniquely named temporary indexes and removes them on cleanup. The shared-alias test checks that maintenance commands refuse a two-index alias without deleting either document. Use a local test account with access to alias metadata and the temporary backing indexes.

```sh
OPENSEARCH_TEST_URL=http://127.0.0.1:9200 go test -tags=integration -race -count=1 ./integration
```

If the service requires credentials, set `OPENSEARCH_TEST_USERNAME` and `OPENSEARCH_TEST_PASSWORD` in your environment. Keep secrets and real customer records out of fixtures, logs and pull requests.

Run the default suite and the live suite after changing an index management command. The default coverage check excludes live tests and benchmarks.

The [million-product benchmark](README.md#one-million-synthetic-products) runs separately. Use it for performance work on a service with spare capacity. Each worker uses `db.Concurrent(ctx)` within the test transaction. The load test reserves part of the test deadline for cleanup. If the process is killed, use the exact name from `Using temporary index` in the test log to check for leftovers. Verify the alias and backing index before removing that test index.

## Commit messages

We use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/) with a required scope. Keep each commit focused on one change. Include its regression tests when applicable.

```text
type(scope): summary
```

- Choose `feat` for a feature, `fix` for a bug fix, `perf` for a performance improvement or `refactor` for a code change that preserves behavior. Other types are `test`, `docs`, `build`, `ci`, `chore`, `style` and `revert`.
- Name the affected area in lowercase, for example `engine`, `query`, `bulk`, `indices`, `settings`, `reindex`, `client`, `integration`, `repo` or `release`. Use hyphens between words.
- Start the summary with a lowercase imperative verb in English. Keep the whole subject within 72 characters and omit the final period.
- For a breaking change, place `!` after the scope and explain the migration in a `BREAKING CHANGE:` footer.

```text
feat(query): support prefix filters
fix(indices): preserve the previous alias on import failure
test(bulk): cover partial write failures
docs(release): document the installation steps
```

Enable the [commit message hook](.githooks/commit-msg) once per clone. This setting applies to the current repository. If you already manage Git hooks, call the script from your existing `commit-msg` hook instead.

```sh
git config --local core.hooksPath .githooks
```

The hook checks the subject format and length. It leaves Git-generated merge, revert and autosquash subjects unchanged.

## Open a pull request

- Describe the behavior you changed and how to reproduce it.
- List the tests you ran and the OpenSearch version used for any integration checks.
- Update the README and changelog for user-visible changes. Call out any mapping changes that require users to rebuild an index.
