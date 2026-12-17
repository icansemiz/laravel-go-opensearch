package opensearch_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func newEngine(t *testing.T) *opensearch.Engine {
	t.Helper()
	engine, err := opensearch.NewEngine(opensearch.Config{Host: "https://search.test", Refresh: "wait_for"})
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func TestInvalidConfig(t *testing.T) {
	for _, cfg := range []opensearch.Config{
		{Host: "localhost:9200"}, {Host: "https://user:secret@search.test"},
		{Host: "https://search.test?token=secret"}, {Host: "http://"},
		{Username: "test"}, {Password: "secret"}, {Timeout: -time.Second}, {Refresh: "sometimes"},
	} {
		if _, err := opensearch.NewEngine(cfg); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("expected a configuration error without credentials, got %v", err)
		}
	}
}

func TestUnsafeIndexNamesNeverReachOpenSearch(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client)
	engine := newEngine(t)
	for _, name := range []string{"", "_all", "*", "shop_*", "products,users", "../users", "test%2Fall", "x?y", ".hidden", strings.Repeat("x", 256)} {
		if _, err := engine.DeleteIndex(client.Context(), name); err == nil {
			t.Errorf("accepted index name %q", name)
		}
	}
	fake.AssertNothingSent()
}

func TestConcurrentIndexCreationAppliesMapping(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Status(404),
		httpclienttest.Text(`{"error":{"type":"resource_already_exists_exception"}}`).WithStatus(400),
		httpclienttest.Text(`{"books":{"aliases":{}}}`),
		httpclienttest.Text(`{"acknowledged":true}`),
	))
	index := &search.Index{
		Name: "books", Key: search.Field{Column: "isbn", Kind: search.String},
		Fields: []search.Field{
			{Column: "title", Match: search.FullText, Sort: true},
			{Column: "price", Kind: search.Float, Filter: true},
		},
	}
	if err := newEngine(t).SyncIndex(client.Context(), index); err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(4)
	request := fake.Sent()[3]
	if request.URL != "https://search.test/books/_mapping" || request.Method != "PUT" ||
		!reflect.DeepEqual(fake.Sent()[1].Data()["mappings"], request.Data()) {
		t.Fatal("expected to apply the same mapping after a concurrent create")
	}
	props := request.Data()["properties"].(map[string]any)
	if props["isbn"].(map[string]any)["type"] != "keyword" ||
		props["price"].(map[string]any)["type"] != "double" ||
		props["title"].(map[string]any)["fields"] == nil {
		t.Fatalf("unexpected mapping %v", props)
	}
}

func TestBulkItemErrors(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Status(200),
		httpclienttest.Text(`{"errors":true,"items":[{"index":{"_id":"a","status":201}},{"index":{"_id":"b","status":400,"error":{"type":"mapper_parsing_exception","reason":"invalid price"}}}]}`),
		httpclienttest.Text(`{"items":[{"delete":{"status":404,"result":"not_found"}}]}`),
		httpclienttest.Text(`{"items":[]}`),
	))
	engine := newEngine(t)
	index := &search.Index{Name: "books", Key: search.Field{Column: "isbn"}}
	ctx := client.Context()
	err := engine.Upsert(ctx, index, []search.Document{
		{Key: "a", Values: map[string]any{"isbn": "a", "title": "two\nlines"}},
		{Key: "b", Values: map[string]any{"isbn": "b"}},
	})
	if err == nil || !strings.Contains(err.Error(), "books/b") || !strings.Contains(err.Error(), "mapper_parsing_exception") {
		t.Fatalf("expected a failure for the second item, got %v", err)
	}
	fake.AssertSent(func(req *httpclienttest.Request) bool {
		return req.URL == "https://search.test/books/_bulk?refresh=wait_for" && strings.Count(string(req.Body), "\n") == 4
	})
	if err := engine.Delete(ctx, index, []any{"missing"}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Delete(ctx, index, []any{"a"}); err == nil {
		t.Fatal("accepted a truncated bulk response")
	}
}

func TestMissingIndex(t *testing.T) {
	client := testapp.New(t)
	httpclienttest.New(client).Respond("*", httpclienttest.Text(`{"error":{"type":"index_not_found_exception"}}`).WithStatus(404))
	ctx := client.Context()
	engine := newEngine(t)
	index := &search.Index{Name: "products"}
	if raw, err := search.Query[testapp.Product]("").Raw(ctx); raw != nil || err != nil {
		t.Fatalf("raw response = %v, %v", raw, err)
	}
	if err := engine.Delete(ctx, index, []any{42}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Flush(ctx, index); err != nil {
		t.Fatal(err)
	}
	if existed, err := engine.DeleteIndex(ctx, index.Name); existed || err != nil {
		t.Fatalf("existed = %t, %v", existed, err)
	}
}

func TestIncompleteFlush(t *testing.T) {
	client := testapp.New(t)
	httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Text(`{"products":{"aliases":{}}}`),
		httpclienttest.Text(`{"_shards":{"failed":0}}`),
		httpclienttest.Text(`{"deleted":2,"failures":[{"status":409}]}`),
	))
	if err := newEngine(t).Flush(client.Context(), &search.Index{Name: "products"}); err == nil || !strings.Contains(err.Error(), "incomplete flush") {
		t.Fatalf("expected a partial flush error, got %v", err)
	}
}

func TestSearchErrors(t *testing.T) {
	client := testapp.New(t)
	ctx := client.Context()
	httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Text("{"),
		httpclienttest.Text(`{"hits":{}}`),
		httpclienttest.Text("wrong path").WithStatus(404),
		httpclienttest.Text(`{"error":{"type":"security_exception"}}`).WithStatus(403),
		httpclienttest.Text(`{"timed_out":true,"hits":{"hits":[]}}`),
		httpclienttest.Text(`{"_shards":{"failed":1},"hits":{"hits":[]}}`),
		httpclienttest.Text(`{"hits":{"hits":[{}]}}`),
		httpclienttest.Text(`{"hits":{"hits":[],"total":{"value":10000,"relation":"gte"}}}`),
	))
	engine := newEngine(t)
	index := &search.Index{Name: "products", Key: search.Field{Column: "id", Kind: search.Int}}
	for _, want := range []string{"invalid search response", "missing hits.hits", "HTTP 404", "security_exception", "timed out", "partial shard", "_id", "exact hit count"} {
		_, err := engine.Search(ctx, index, search.Request{Limit: 10, Count: want == "exact hit count"})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want %q", err, want)
		}
	}
}

func TestUnsupportedRequests(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client)
	engine := newEngine(t)
	index := &search.Index{Name: "products", Key: search.Field{Column: "id", Kind: search.Int}}
	for _, req := range []search.Request{
		{Mode: search.SemanticSearch}, {Mode: search.HybridSearch},
		{Filters: []search.Filter{{Column: "id", Op: search.Op(99)}}},
		{Filters: []search.Filter{{Column: "id", Op: search.Less, Value: nil}}},
		{Filters: []search.Filter{{Column: "id", Op: search.In, Values: []any{nil}}}},
	} {
		if _, err := engine.Search(client.Context(), index, req); err == nil {
			t.Errorf("accepted unsupported request %v", req)
		}
	}
	fake.AssertNothingSent()
}

func TestExplicitKeyOrdering(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Text(`{"hits":{"hits":[]}}`))
	_, err := search.Query[testapp.Product]("fruit").OrderByDesc("price").OrderBy("id").Keys(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(1)
	got := fake.Sent()[0].Data()["sort"]
	want := []any{map[string]any{"price": "desc"}, map[string]any{"id": "asc"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sort = %v, want %v", got, want)
	}
}

func TestFilterClauses(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Text(`{"hits":{"hits":[]}}`))
	_, err := search.Query[testapp.Product]("").WhereEq("category", nil).WhereNe("category", nil).
		WhereNe("category", "Fruit").WhereIn("id", []int64{1, 2}).WhereNotIn("name", []string{"Pear"}).
		WhereIn("id", []int64{}).WhereNotIn("id", []int64{}).Keys(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(1)
	type object = map[string]any
	categoryExists := object{"exists": object{"field": "category"}}
	nameExists := object{"exists": object{"field": "name.keyword"}}
	want := []any{
		object{"bool": object{"must_not": categoryExists}},
		categoryExists,
		object{"bool": object{"filter": categoryExists, "must_not": object{"term": object{"category": "Fruit"}}}},
		object{"terms": object{"id": []any{float64(1), float64(2)}}},
		object{"bool": object{"filter": nameExists, "must_not": object{"terms": object{"name.keyword": []any{"Pear"}}}}},
		object{"match_none": object{}}, object{"match_all": object{}},
	}
	got := fake.Sent()[0].Data()["query"].(object)["bool"].(object)["filter"]
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filters = %v, want %v", got, want)
	}
}
