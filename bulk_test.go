package opensearch_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestBulkValidationBeforeSending(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client)
	engine := newEngine(t)
	index := &search.Index{Name: "products", Key: search.Field{Column: "id"}}
	ctx := client.Context()
	if err := engine.Upsert(ctx, index, nil); err != nil {
		t.Fatal(err)
	}
	if err := engine.Delete(ctx, index, nil); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		values map[string]any
		want   string
	}{
		{map[string]any{"name": "missing key"}, "no id key"},
		{map[string]any{"id": "\xff"}, "encoding bulk request"},
		{map[string]any{"id": 2, "price": make(chan int)}, "encoding bulk request"},
	} {
		err := engine.Upsert(ctx, index, []search.Document{{Values: map[string]any{"id": 1}}, {Values: tc.values}})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("error = %v, want %s", err, tc.want)
		}
	}
	if err := engine.Delete(ctx, index, []any{1, "\xff"}); err == nil || !strings.Contains(err.Error(), "encoding bulk request") {
		t.Errorf("invalid delete key: %v", err)
	}
	fake.AssertNothingSent()
}

func TestBulkRequestFailures(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Status(403),
		httpclienttest.Status(503),
		httpclienttest.Text("{"),
		httpclienttest.Text(`{"items":[{"index":{"status":200}}]}`),
	))
	engine := newEngine(t)
	index := &search.Index{Name: "products", Key: search.Field{Column: "id"}}
	ctx := client.Context()
	err := engine.Upsert(ctx, index, []search.Document{{Values: map[string]any{"id": 1}}})
	if err == nil || !strings.Contains(err.Error(), "HEAD /products: HTTP 403") {
		t.Fatalf("unexpected index check: %v", err)
	}
	for _, want := range []string{"HTTP 503", "invalid bulk response", "missing bulk delete result"} {
		if err := engine.Delete(ctx, index, []any{1}); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %s", err, want)
		}
	}
	fake.AssertSentCount(4)
}

func TestCanceledBulkStopsRetrying(t *testing.T) {
	client := testapp.New(t)
	ctx, cancel := context.WithCancel(client.Context())
	defer cancel()
	fake := httpclienttest.New(client).Respond("*", httpclienttest.AnswerFunc(func(*httpclienttest.Request) httpclienttest.Answer {
		cancel()
		return httpclienttest.Text(`{"error":{"type":"cluster_block_exception"}}`).WithStatus(403)
	}))
	err := newEngine(t).Delete(ctx, &search.Index{Name: "products"}, []any{1})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
	fake.AssertSentCount(1)
}

func TestBulkRetriesOnlyFullyBlockedBatches(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Text(`{"items":[{"delete":{"status":403,"error":{"type":"cluster_block_exception"}}}]}`),
		httpclienttest.Text(`{"items":[{"delete":{"status":200}}]}`),
		httpclienttest.Text(`{"items":[{"delete":{"status":200}},{"delete":{"status":403,"error":{"type":"cluster_block_exception"}}}]}`),
	))
	engine := newEngine(t)
	index := &search.Index{Name: "products"}
	if err := engine.Delete(client.Context(), index, []any{1}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Delete(client.Context(), index, []any{2, 3}); err == nil {
		t.Fatal("expected a partial failure")
	}
	fake.AssertSentCount(3)
}
