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
	fake.AssertSentCount(2)
	for _, req := range fake.Sent() {
		if req.Method != "HEAD" {
			t.Errorf("unexpected %s", req.Method)
		}
	}
}

func TestSyncIndexFailures(t *testing.T) {
	missing := httpclienttest.Status(404)
	exists := httpclienttest.Status(200)
	for _, tc := range []struct {
		name      string
		responses []httpclienttest.Answer
		want      string
	}{
		{"create", []httpclienttest.Answer{missing, httpclienttest.Status(403), missing}, "HTTP 403"},
		{"settings", []httpclienttest.Answer{exists, httpclienttest.Status(503)}, "HTTP 503"},
		{"static shard count", []httpclienttest.Answer{exists, httpclienttest.Text(`{"products":{"settings":{"index.number_of_shards":"1"}}}`)}, "requested 3"},
		{"mapping", []httpclienttest.Answer{exists, httpclienttest.Text(`{"products":{"settings":{"index.number_of_shards":"3"}}}`), httpclienttest.Status(400)}, "HTTP 400"},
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
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(httpclienttest.Status(200), ack, ack))
	engine, err := opensearch.NewEngine(opensearch.Config{Settings: opensearch.Settings{"number_of_replicas": 0, "refresh_interval": "5s", "analysis": map[string]any{}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.SyncIndex(client.Context(), &search.Index{Name: "products", Key: search.Field{Column: "id", Kind: search.Int}}); err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(3)
	request := fake.Sent()[2]
	patch := request.Data()["index"].(map[string]any)
	if request.Method != "PUT" || !strings.HasSuffix(request.URL, "/products/_settings") || len(patch) != 2 || patch["number_of_replicas"] != float64(0) || patch["refresh_interval"] != "5s" {
		t.Fatalf("unexpected settings request %s %s", request.URL, request.Body)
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
		{"invalid refresh", []httpclienttest.Answer{httpclienttest.Text("{")}, "invalid refresh response"},
		{"failed shard", []httpclienttest.Answer{httpclienttest.Text(`{"_shards":{"failed":1}}`)}, "failed on 1 shards"},
		{"index disappeared", []httpclienttest.Answer{refreshed, httpclienttest.Text(`{"error":{"type":"index_not_found_exception"}}`).WithStatus(404)}, ""},
		{"delete denied", []httpclienttest.Answer{refreshed, httpclienttest.Status(403)}, "HTTP 403"},
		{"invalid deletion", []httpclienttest.Answer{refreshed, httpclienttest.Text("{")}, "invalid delete-by-query response"},
		{"timeout", []httpclienttest.Answer{refreshed, httpclienttest.Text(`{"deleted":1,"timed_out":true}`)}, "incomplete flush"},
		{"success", []httpclienttest.Answer{refreshed, httpclienttest.Text(`{"deleted":2,"failures":[]}`)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testapp.New(t)
			fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(tc.responses...))
			err := newEngine(t).Flush(client.Context(), &search.Index{Name: "products"})
			if (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			fake.AssertSentCount(len(tc.responses))
			if !strings.HasSuffix(fake.Sent()[0].URL, "/products/_refresh") {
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
