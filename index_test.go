package opensearch_test

import (
	"errors"
	"strings"
	"testing"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestSyncIndexValidation(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Status(404))
	ctx := client.Context()
	engine := newEngine(t)
	if err := engine.SyncIndex(ctx, &search.Index{Name: "products", Dimensions: 3}); err == nil || !strings.Contains(err.Error(), "text indexes only") {
		t.Errorf("embedding index: %v", err)
	}
	fake.AssertNothingSent()
	if err := engine.SyncIndex(ctx, &search.Index{Name: strings.Repeat("x", 237)}); err == nil || !strings.Contains(err.Error(), "236 bytes") {
		t.Errorf("index name too long for suffix: %v", err)
	}
	fake.AssertNotSent(func(r *httpclienttest.Request) bool { return r.Method != "HEAD" && r.Method != "GET" })
}

func TestSyncIndexFailures(t *testing.T) {
	missing := httpclienttest.Status(404)
	exists := httpclienttest.Status(200)
	concrete := httpclienttest.Text(`{"products":{"aliases":{}}}`)
	for _, tc := range []struct {
		name      string
		responses []httpclienttest.Answer
		want      string
	}{
		{"create", []httpclienttest.Answer{missing, httpclienttest.Status(403), missing}, "HTTP 403"},
		{"settings", []httpclienttest.Answer{exists, concrete, httpclienttest.Status(503)}, "HTTP 503"},
		{"static shard count", []httpclienttest.Answer{exists, concrete, httpclienttest.Text(`{"products":{"settings":{"index.number_of_shards":"1"}}}`)}, "requested 3"},
		{"mapping", []httpclienttest.Answer{exists, concrete, httpclienttest.Text(`{"products":{"settings":{"index.number_of_shards":"3"}}}`), httpclienttest.Status(400)}, "HTTP 400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testapp.New(t)
			fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(tc.responses...))
			engine, err := opensearch.NewEngine(opensearch.Config{Settings: opensearch.Settings{"number_of_shards": 3}})
			if err != nil {
				t.Fatal(err)
			}
			err = engine.SyncIndex(client.Context(), &search.Index{Name: "products", Key: search.Field{Column: "id", Kind: search.Int}})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %s", err, tc.want)
			}
			if tc.name == "static shard count" && !errors.Is(err, opensearch.ErrReindexRequired) {
				t.Fatalf("expected ErrReindexRequired, got %v", err)
			}
			fake.AssertSentCount(len(tc.responses))
		})
	}
}

func TestSyncUpdatesDynamicSettings(t *testing.T) {
	client := testapp.New(t)
	ack := httpclienttest.Text(`{"acknowledged":true}`)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(httpclienttest.Status(200), managedAlias(), ack, ack))
	engine, err := opensearch.NewEngine(opensearch.Config{Settings: opensearch.Settings{"number_of_replicas": 0, "refresh_interval": "5s", "analysis": map[string]any{}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.SyncIndex(client.Context(), &search.Index{Name: "tests_products", Key: search.Field{Column: "id", Kind: search.Int}}); err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(4)
	if !strings.HasSuffix(fake.Sent()[2].URL, "/"+oldIndex+"/_mapping") {
		t.Fatalf("mapping target = %s", fake.Sent()[2].URL)
	}
	request := fake.Sent()[3]
	patch := request.Data()["index"].(map[string]any)
	if request.Method != "PUT" || !strings.HasSuffix(request.URL, "/"+oldIndex+"/_settings") || len(patch) != 2 || patch["number_of_replicas"] != float64(0) || patch["refresh_interval"] != "5s" {
		t.Fatalf("unexpected settings request %s %s", request.URL, request.Body)
	}
}

func TestIndexCommandsRejectSharedAliases(t *testing.T) {
	const shared = `{
		"first":{"aliases":{"tests_products":{"is_write_index":true}}},
		"second":{"aliases":{"tests_products":{}}}
	}`
	for _, command := range []string{"search:flush Product", "search:import Product --fresh", "search:index Product", "search:delete-index Product"} {
		t.Run(command, func(t *testing.T) {
			client := testapp.New(t)
			fake := httpclienttest.New(client).Respond("*", httpclienttest.Text(shared))
			client.Command(command).AssertFailed().AssertErrorOutputContains("ambiguous or external alias")
			fake.AssertNotSent(func(r *httpclienttest.Request) bool {
				return r.Method != "GET" && r.Method != "HEAD"
			})
		})
	}

	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Text(shared))
	ctx := client.Context()
	err := opensearch.From(ctx).UpdateIndexSettings(ctx, "tests_products", opensearch.Settings{"number_of_replicas": 0})
	if err == nil || !strings.Contains(err.Error(), "ambiguous or external alias") {
		t.Fatalf("settings update for a shared alias returned %v", err)
	}
	fake.AssertSentCount(1)
	fake.AssertNotSent(func(r *httpclienttest.Request) bool { return r.Method != "GET" })
}

func TestFlushPinsManagedGeneration(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		managedAlias(), httpclienttest.Text(`{"_shards":{"failed":0}}`), httpclienttest.Text(`{"deleted":2}`),
	))
	client.Command("search:flush Product").AssertSuccessful()
	if len(fake.Sent()) != 3 {
		t.Fatalf("expected three requests, got %d", len(fake.Sent()))
	}
	for i, path := range []string{"tests_products/_alias", oldIndex + "/_refresh", oldIndex + "/_delete_by_query?refresh=true"} {
		if got := fake.Sent()[i].URL; !strings.HasSuffix(got, "/"+path) {
			t.Errorf("request %d = %s, expected %s", i, got, path)
		}
	}
}

func TestFlushFailures(t *testing.T) {
	refreshed := httpclienttest.Text(`{"_shards":{"failed":0}}`)
	for _, tc := range []struct {
		name      string
		responses []httpclienttest.Answer
		want      string
	}{
		{"refresh unavailable", []httpclienttest.Answer{httpclienttest.Status(503)}, "HTTP 503"},
		{"gone before refresh", []httpclienttest.Answer{httpclienttest.Text(`{"error":{"type":"index_not_found_exception"}}`).WithStatus(404)}, ""},
		{"invalid refresh", []httpclienttest.Answer{httpclienttest.Text("{")}, "invalid refresh response"},
		{"missing shard status", []httpclienttest.Answer{httpclienttest.Text(`{}`)}, "missing shard status"},
		{"failed shard", []httpclienttest.Answer{httpclienttest.Text(`{"_shards":{"failed":1}}`)}, "failed on 1 shards"},
		{"index disappeared", []httpclienttest.Answer{refreshed, httpclienttest.Text(`{"error":{"type":"index_not_found_exception"}}`).WithStatus(404)}, ""},
		{"delete denied", []httpclienttest.Answer{refreshed, httpclienttest.Status(403)}, "HTTP 403"},
		{"invalid deletion", []httpclienttest.Answer{refreshed, httpclienttest.Text("{")}, "invalid delete-by-query response"},
		{"timeout", []httpclienttest.Answer{refreshed, httpclienttest.Text(`{"deleted":1,"timed_out":true}`)}, "incomplete flush"},
		{"conflicts", []httpclienttest.Answer{refreshed, httpclienttest.Text(`{"deleted":1,"version_conflicts":1}`)}, "incomplete flush"},
		{"short delete", []httpclienttest.Answer{refreshed, httpclienttest.Text(`{"total":2,"deleted":1}`)}, "incomplete flush"},
		{"success", []httpclienttest.Answer{refreshed, httpclienttest.Text(`{"deleted":2,"failures":[]}`)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testapp.New(t)
			replies := append([]httpclienttest.Answer{httpclienttest.Text(`{"products":{"aliases":{}}}`)}, tc.responses...)
			fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(replies...))
			err := newEngine(t).Flush(client.Context(), &search.Index{Name: "products"})
			if (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			fake.AssertSentCount(len(replies))
			if !strings.HasSuffix(fake.Sent()[1].URL, "/products/_refresh") {
				t.Fatal("expected refresh before delete")
			}
		})
	}
}

func TestDeleteIndexChecksAcknowledgement(t *testing.T) {
	found := httpclienttest.Text(`{"products":{"aliases":{}}}`)
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		found, httpclienttest.Text(`{"error":{"type":"index_not_found_exception"}}`).WithStatus(404),
		found, httpclienttest.Text("{"),
		found, httpclienttest.Text(`{"acknowledged":false}`),
		found, httpclienttest.Text(`{"acknowledged":true}`),
	))
	engine := newEngine(t)
	for _, tc := range []struct {
		deleted bool
		want    string
	}{
		{false, ""}, {false, "invalid index response"}, {false, "not acknowledged"}, {true, ""},
	} {
		deleted, err := engine.DeleteIndex(client.Context(), "products")
		if deleted != tc.deleted || (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("deleted=%t err=%v, want %t %q", deleted, err, tc.deleted, tc.want)
		}
	}
	fake.AssertSentCount(8)
}
