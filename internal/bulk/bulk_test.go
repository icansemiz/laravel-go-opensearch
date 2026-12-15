package bulk

import (
	"context"
	"errors"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/httpclient"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/client"
)

func TestBatchEncoding(t *testing.T) {
	index := &search.Index{Key: search.Field{Column: "sku"}}
	b, err := EncodeDocuments(index, []search.Document{{Values: object{"sku": "sku\n1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(b.data), `{"index":{"_id":"sku\n1"}}`+"\n"+`{"sku":"sku\n1"}`+"\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	for _, values := range []object{{"id": 1}, {"sku": "\xff"}, {"sku": 2, "bad": make(chan bool)}} {
		if _, err := EncodeDocuments(index, []search.Document{{Values: values}}); err == nil {
			t.Errorf("accepted %v", values)
		}
	}
	if _, err := EncodeDeletes([]any{"\xff"}); err == nil {
		t.Error("accepted invalid UTF-8")
	}
}

func TestDeleteBatchResponses(t *testing.T) {
	app := laraveltest.New(t, laravel.Options{})
	api := &client.Client{HTTP: httpclient.BaseURL("https://search.test")}
	ctx, cancel := context.WithCancel(app.Context())
	defer cancel()
	fake := httpclienttest.New(app).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Text(`{"error":{"type":"index_not_found_exception"}}`).WithStatus(404),
		httpclienttest.Status(503),
		httpclienttest.Text(`{"items":[{"delete":{"status":404,"result":"not_found"}}]}`),
		httpclienttest.AnswerFunc(func(*httpclienttest.Request) httpclienttest.Answer {
			cancel()
			return httpclienttest.Text(`{"items":[{"delete":{"status":403,"error":{"type":"cluster_block_exception"}}}]}`)
		}),
	))
	batch, err := EncodeDeletes([]any{"a"})
	if err != nil {
		t.Fatal(err)
	}
	send := func() error { return batch.Send(ctx, api, "products", "true") }
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if err := send(); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("error = %v", err)
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if err := send(); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	fake.AssertSentCount(4)
}

func TestFailedItemsAreNotReplayed(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"{", "invalid bulk response"},
		{`{"items":[]}`, "0 results"},
		{`{"items":[{},{}]}`, "position 0"},
		{`{"items":[{"index":{"status":201}},{"index":{"_id":"2","status":400}}]}`, "products/2"},
		{`{"items":[{"index":{"status":201}},{"index":{"error":{"type":"cluster_block_exception"}}}]}`, "blocked 1 of 2"},
	} {
		err := check("products", "index", 2, []byte(tc.body))
		if err == nil || !strings.Contains(err.Error(), tc.want) || errors.Is(err, client.ErrBlocked) {
			t.Errorf("reply %s: %v, want non-retryable %q", tc.body, err, tc.want)
		}
	}
}
