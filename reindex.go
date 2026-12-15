package opensearch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/indices"
)

type reindexCommand struct{}

func (*reindexCommand) Name() string { return "opensearch:reindex" }
func (*reindexCommand) Description() string {
	return "Rebuild a searchable model behind its live OpenSearch alias"
}
func (*reindexCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "MODEL", Description: "Searchable model name", Required: true}}
}
func (*reindexCommand) Run(ctx context.Context, c *console.Console) error {
	result, err := Reindex(ctx, c.Args[0])
	if err != nil {
		return err
	}
	c.Successf("Reindexed %d rows. %s now points to %s. Previous index retained as %s.", result.Rows, result.Alias, result.Current, result.Previous)
	return nil
}

// ReindexResult identifies the retained generation and the new active index.
type ReindexResult struct {
	Alias    string `json:"alias"`
	Previous string `json:"previous"`
	Current  string `json:"current"`
	Rows     int    `json:"rows"`
}

type reindexKey struct{}
type reindexTask struct{ result ReindexResult }

// Reindex rebuilds a model from its database rows and swaps the search alias
// atomically. The previous index is retained until explicitly removed.
func Reindex(ctx context.Context, model string) (ReindexResult, error) {
	var task reindexTask
	if config.From(ctx).Search.Engine != "opensearch" || model == "" {
		return task.result, errors.New("opensearch: reindex requires SEARCH_ENGINE=opensearch and a model name")
	}
	// SyncIndexes resolves the registered model, tags, custom index name and prefix.
	searcher := laravel.ServicesOf[*search.Searcher](ctx)
	_, err := searcher.SyncIndexes(context.WithValue(ctx, reindexKey{}, &task), model)
	if err == nil && task.result.Current == "" {
		err = errors.New("opensearch: package engine is not active")
	}
	return task.result, err
}

func (task *reindexTask) run(ctx context.Context, engine *Engine, index *search.Index) (err error) {
	e, err := engine.resolve(ctx, index.Name)
	if err != nil {
		return err
	}
	old, err := e.indices.Current(ctx, index.Name)
	if err != nil {
		return fmt.Errorf("opensearch: cannot rebuild %s, run search:index first: %w", index.Name, err)
	}
	if old == index.Name {
		return fmt.Errorf("opensearch: %s is a concrete index, use a new SEARCH_PREFIX for managed aliases", old)
	}
	before, err := e.indices.Sequence(ctx, old)
	if err != nil {
		return err
	}
	next := indices.Generation(index.Name)
	if err := e.indices.Create(ctx, index, next, false); err != nil {
		return err
	}
	// A lost alias response is ambiguous. Never drop a potentially active index.
	swapping := false
	defer func() {
		if !swapping {
			_, cleanupErr := e.indices.Drop(context.WithoutCancel(ctx), next)
			err = errors.Join(err, cleanupErr)
		}
	}()
	model := reflect.Zero(index.Model).Interface()
	target := &backfill{Engine: e, name: next}
	loader, err := search.New(search.Config{
		Models: []any{model}, Engine: "opensearch", Engines: map[string]search.Engine{"opensearch": target},
		Prefix: config.From(ctx).Search.Prefix,
	})
	if err != nil {
		return err
	}
	imported, err := loader.Import(ctx, index.Model.String(), false)
	if err != nil {
		return err
	}
	if err := e.indices.RefreshIndex(ctx, next); err != nil {
		return err
	}
	if err := e.indices.VerifyCount(ctx, next, imported.Rows); err != nil {
		return err
	}

	// Drain in-flight writes for the final sequence check. Reads remain available.
	settings, err := e.IndexSettings(ctx, old)
	if err != nil {
		return err
	}
	if shards, ok := settings["number_of_shards"].(int); ok && len(before) != shards {
		return fmt.Errorf("opensearch: missing primary shards for %s", old)
	}
	if fmt.Sprint(settings["blocks.write"]) == "true" {
		return fmt.Errorf("opensearch: %s is already write-blocked", old)
	}
	defer func() {
		unblock := e.UpdateIndexSettings(context.WithoutCancel(ctx), old, Settings{"blocks.write": settings["blocks.write"]})
		err = errors.Join(err, unblock)
	}()
	if err := e.indices.BlockWrites(ctx, old); err != nil {
		return err
	}
	after, err := e.indices.Sequence(ctx, old)
	if err != nil {
		return err
	}
	if !maps.Equal(before, after) {
		return errors.New("opensearch: source changed during reindex, retry with search sync workers paused")
	}

	swapping = true
	if err := e.indices.Swap(ctx, index.Name, old, next); err != nil {
		return err
	}
	task.result = ReindexResult{Alias: index.Name, Previous: old, Current: next, Rows: imported.Rows}
	return nil
}

// A private importer keeps the live engine and application queue configuration untouched.
type backfill struct {
	*Engine
	name string
}

func (b *backfill) Upsert(ctx context.Context, index *search.Index, docs []search.Document) error {
	target := *index
	target.Name = b.name
	return b.Engine.Upsert(ctx, &target, docs)
}

func (b *backfill) Delete(ctx context.Context, index *search.Index, keys []any) error {
	target := *index
	target.Name = b.name
	return b.Engine.Delete(ctx, &target, keys)
}
