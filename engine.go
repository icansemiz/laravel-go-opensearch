package opensearch

import (
	"context"
	"errors"
	"fmt"

	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/bulk"
	"github.com/icansemiz/laravel-go-opensearch/internal/client"
	"github.com/icansemiz/laravel-go-opensearch/internal/indices"
)

// SyncIndex creates the index or applies the current model's mapping.
func (e *Engine) SyncIndex(ctx context.Context, index *search.Index) error {
	if task, ok := ctx.Value(reindexKey{}).(*reindexTask); ok {
		return task.run(ctx, e, index)
	}
	e, err := e.resolve(ctx, index.Name)
	if err != nil {
		return err
	}
	return e.ensureIndex(ctx, index, true)
}

func (e *Engine) ensureIndex(ctx context.Context, index *search.Index, update bool) error {
	if index.Dimensions > 0 {
		return errors.New("opensearch: this engine supports text indexes only, remove SearchEmbeddingDimensions")
	}

	_, err := e.api.Index(ctx, "HEAD", index.Name, "", nil)
	switch err {
	case nil:
		if !update {
			return nil
		}
	case client.ErrMissing:
		physical := indices.Generation(index.Name)
		err := e.indices.Create(ctx, index, physical, true)
		if err == nil {
			return nil
		}
		// If another writer won, the alias now has a write index.
		if err != client.ErrExists {
			if _, check := e.api.Index(ctx, "HEAD", index.Name, "", nil); check != nil {
				return err
			}
		}
	default:
		return err
	}

	if desired, ok := e.cfg.Settings["number_of_shards"]; ok {
		current, err := e.IndexSettings(ctx, index.Name)
		if err != nil {
			return err
		}
		if current["number_of_shards"] != desired {
			return fmt.Errorf("%w: %s has %v shards, requested %v", ErrReindexRequired, index.Name, current["number_of_shards"], desired)
		}
	}
	if err := e.indices.UpdateMapping(ctx, index); err != nil {
		return err
	}
	patch := Settings{}
	for _, key := range []string{"number_of_replicas", "refresh_interval"} {
		if v, ok := e.cfg.Settings[key]; ok {
			patch[key] = v
		}
	}
	return e.UpdateIndexSettings(ctx, index.Name, patch)
}

// Upsert replaces each document by its model key, creating the index on first use.
func (e *Engine) Upsert(ctx context.Context, index *search.Index, documents []search.Document) error {
	if len(documents) == 0 {
		return nil
	}
	e, err := e.resolve(ctx, index.Name)
	if err != nil {
		return err
	}
	batch, err := bulk.EncodeDocuments(index, documents)
	if err != nil {
		return err
	}
	if err := e.ensureIndex(ctx, index, false); err != nil {
		return err
	}
	return batch.Send(ctx, e.api, index.Name, e.cfg.Refresh)
}

// Delete removes documents by key. Missing keys and indexes are ignored.
func (e *Engine) Delete(ctx context.Context, index *search.Index, keys []any) error {
	if len(keys) == 0 {
		return nil
	}
	e, err := e.resolve(ctx, index.Name)
	if err != nil {
		return err
	}
	batch, err := bulk.EncodeDeletes(keys)
	if err != nil {
		return err
	}
	return batch.Send(ctx, e.api, index.Name, e.cfg.Refresh)
}

// Flush removes all documents while preserving the index and its mapping.
func (e *Engine) Flush(ctx context.Context, index *search.Index) error {
	e, err := e.resolve(ctx, index.Name)
	if err != nil {
		return err
	}
	if err := e.indices.RefreshIndex(ctx, index.Name); err != nil {
		if err == client.ErrMissing {
			return nil
		}
		return err
	}
	return e.indices.DeleteAll(ctx, index)
}

// DeleteIndex drops one named index and reports whether it existed.
func (e *Engine) DeleteIndex(ctx context.Context, name string) (bool, error) {
	e, err := e.resolve(ctx, name)
	if err != nil {
		return false, err
	}
	physical, err := e.indices.Current(ctx, name)
	if err == client.ErrMissing {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return e.indices.Drop(ctx, physical)
}
