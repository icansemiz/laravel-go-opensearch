package opensearch

import (
	"context"
	"errors"

	"go.laravel.com/config"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/client"
	dsl "github.com/icansemiz/laravel-go-opensearch/internal/query"
)

// Search returns model keys in OpenSearch order and preserves the raw response.
func (e *Engine) Search(ctx context.Context, index *search.Index, request search.Request) (search.Hits, error) {
	page, _ := ctx.Value(cursorKey{}).(*dsl.Cursor)
	params, err := dsl.Build(index, request, page)
	if err != nil {
		return search.Hits{}, err
	}
	e, err = e.resolve(ctx, index.Name)
	if err != nil {
		return search.Hits{}, err
	}
	body, err := e.api.Index(ctx, "POST", index.Name, "/_search", params)
	if err == client.ErrMissing {
		return search.Hits{}, nil
	}
	if err != nil {
		return search.Hits{}, err
	}
	hits, err := dsl.ReadHits(body, request.Count)
	if err == nil && page != nil {
		err = page.Finish(&hits, body)
	}
	return hits, err
}

// Page contains one page of models. Next is empty after the last page.
type Page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next"`
}

type cursorKey struct{}

// CursorPaginate walks a live search using search_after with a stable key tie-breaker.
// Pass "" for the first page. Keep the query and ordering the same between pages.
func CursorPaginate[T any](ctx context.Context, query *search.Builder[T], size int, cursor string) (Page[T], error) {
	var result Page[T]
	if size < 1 || size >= 10000 {
		return result, errors.New("opensearch: cursor size must be between 1 and 9999")
	}
	if config.From(ctx).Search.Engine != "opensearch" {
		return result, errors.New("opensearch: cursor pagination requires SEARCH_ENGINE=opensearch")
	}
	page, err := dsl.NewCursor(size, cursor)
	if err != nil {
		return result, err
	}
	items, err := query.Limit(size + 1).Get(context.WithValue(ctx, cursorKey{}, page))
	if err != nil {
		return result, err
	}
	return Page[T]{Items: items, Next: page.Next}, nil
}
