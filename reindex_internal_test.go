package opensearch

import (
	"reflect"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/search"
)

func TestBackfillDeletesOnlyFromNewGeneration(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{})
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Text(`{"items":[{"delete":{"status":200}}]}`))
	engine, err := NewEngine(Config{Host: "https://search.test"})
	if err != nil {
		t.Fatal(err)
	}
	target := backfill{Engine: engine, name: "products-v-0123456789abcdef"}
	index := &search.Index{Name: "products"}
	if err := target.Delete(client.Context(), index, []any{12}); err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(1)
	r := fake.Sent()[0]
	if index.Name != "products" || r.URL != "https://search.test/"+target.name+"/_bulk?refresh=false" || string(r.Body) != `{"delete":{"_id":"12"}}`+"\n" {
		t.Fatalf("live index %s, backfill request %s %s", index.Name, r.URL, r.Body)
	}
}

func TestReindexInvalidModelCleansUpGeneration(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{})
	ack := httpclienttest.Text(`{"acknowledged":true}`)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Text(`{"products-v-0123456789abcdef":{"aliases":{"products":{"is_write_index":true}}}}`),
		httpclienttest.Text(`{"indices":{"products-v-0123456789abcdef":{"shards":{"0":[{"routing":{"primary":true},"seq_no":{"max_seq_no":1}}]}}}}`),
		ack, ack,
	))
	engine, err := NewEngine(Config{Host: "https://search.test"})
	if err != nil {
		t.Fatal(err)
	}
	type Unsearchable struct{ ID int64 }
	index := &search.Index{Name: "products", Model: reflect.TypeFor[Unsearchable](), Key: search.Field{Column: "id", Kind: search.Int}}
	var task reindexTask
	err = task.run(client.Context(), engine, index)
	if err == nil || !strings.Contains(err.Error(), "Unsearchable") {
		t.Fatalf("expected invalid model error, got %v", err)
	}
	fake.AssertSentCount(4)
	req := fake.Sent()
	if req[2].Method != "PUT" || req[3].Method != "DELETE" || req[2].URL != req[3].URL || strings.HasSuffix(req[3].URL, "products-v-0123456789abcdef") {
		t.Fatalf("created %s, cleaned up %s", req[2].URL, req[3].URL)
	}
}
