package opensearch_test

import (
	"fmt"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestReindexStopsBeforeSwitchOnCountMismatch(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		managedAlias(),
		primaryStats(42),
		httpclienttest.Text(`{"acknowledged":true}`),
		httpclienttest.Text(`{"_shards":{"failed":0}}`),
		httpclienttest.Text(`{"count":3,"_shards":{"failed":0}}`),
		httpclienttest.Text(`{"acknowledged":true}`),
	))
	_, err := opensearch.Reindex(client.Context(), "Product")
	if err == nil || !strings.Contains(err.Error(), "verify") {
		t.Fatalf("unexpected error %v", err)
	}
	fake.AssertSentCount(6)
	created := fake.Sent()[2]
	removed := fake.Sent()[5]
	if created.Method != "PUT" || removed.Method != "DELETE" || created.URL != removed.URL || strings.Contains(removed.URL, oldIndex) {
		t.Fatalf("unexpected cleanup %v %v", created.URL, removed.URL)
	}
	fake.AssertNotSent(func(req *httpclienttest.Request) bool { return strings.HasSuffix(req.URL, "/_aliases") })
}

func TestReindexAbortsOnConcurrentChanges(t *testing.T) {
	client := testapp.New(t)
	ack := httpclienttest.Text(`{"acknowledged":true}`)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		managedAlias(),
		primaryStats(42), ack,
		httpclienttest.Text(`{"_shards":{"failed":0}}`),
		httpclienttest.Text(`{"count":0,"_shards":{"failed":0}}`),
		httpclienttest.Text(fmt.Sprintf(`{"%s":{"settings":{"index.number_of_shards":"1"}}}`, oldIndex)),
		ack, primaryStats(43), ack, ack,
	))
	client.Command("opensearch:reindex Product").AssertFailed().AssertErrorOutputContains("source changed")
	fake.AssertSentCount(10)
	requests := fake.Sent()
	if !strings.HasSuffix(requests[8].URL, oldIndex+"/_settings") || !strings.Contains(string(requests[8].Body), `"blocks.write":null`) {
		t.Fatal("expected to restore writes on the old index")
	}
	if requests[9].Method != "DELETE" || requests[9].URL != requests[2].URL {
		t.Fatal("expected to delete only the unused generation")
	}
	fake.AssertNotSent(func(req *httpclienttest.Request) bool { return strings.HasSuffix(req.URL, "/_aliases") })
}

func TestReindexRequiresActivePackage(t *testing.T) {
	client := testapp.New(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Packages = nil
		options.SearchEngines = map[string]search.Engine{"opensearch": search.Discard{}}
	}))
	for _, tc := range []struct{ model, want string }{
		{"", "model name"}, {"Product", "package engine is not active"},
	} {
		if _, err := opensearch.Reindex(client.Context(), tc.model); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %s", tc.model, err, tc.want)
		}
	}
}

const oldIndex = "tests_products-v-1234567890abcdef"

func managedAlias() httpclienttest.Answer {
	return httpclienttest.Text(`{"` + oldIndex + `":{"aliases":{"tests_products":{"is_write_index":true}}}}`)
}

func primaryStats(sequence int) httpclienttest.Answer {
	return httpclienttest.Text(fmt.Sprintf(`{"indices":{"%s":{"shards":{"0":[{"routing":{"primary":true},"seq_no":{"max_seq_no":%d}}]}}}}`, oldIndex, sequence))
}

func TestReindexPreconditions(t *testing.T) {
	for _, tc := range []struct {
		name      string
		responses []httpclienttest.Answer
		want      string
	}{
		{"missing alias", []httpclienttest.Answer{httpclienttest.Status(404)}, "run search:index first"},
		{"invalid alias response", []httpclienttest.Answer{httpclienttest.Text("{")}, "cannot rebuild"},
		{"external alias", []httpclienttest.Answer{httpclienttest.Text(`{"external":{"aliases":{"tests_products":{"is_write_index":true}}}}`)}, "external alias"},
		{"concrete index", []httpclienttest.Answer{httpclienttest.Text(`{"tests_products":{"aliases":{}}}`)}, "concrete index"},
		{"stats unavailable", []httpclienttest.Answer{managedAlias(), httpclienttest.Status(503)}, "HTTP 503"},
		{"invalid stats", []httpclienttest.Answer{managedAlias(), httpclienttest.Text("{")}, "json"},
		{"missing primary", []httpclienttest.Answer{managedAlias(), httpclienttest.Text(`{"indices":{"` + oldIndex + `":{"shards":{"0":[{"routing":{"primary":false},"seq_no":{"max_seq_no":42}}]}}}}`)}, "missing primary"},
		{"create failed", []httpclienttest.Answer{managedAlias(), primaryStats(42), httpclienttest.Status(403)}, "HTTP 403"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testapp.New(t)
			fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(tc.responses...))
			result, err := opensearch.Reindex(client.Context(), "Product")
			if err == nil || !strings.Contains(err.Error(), tc.want) || result.Current != "" {
				t.Fatalf("result = %+v, error = %v, want %s", result, err, tc.want)
			}
			fake.AssertSentCount(len(tc.responses))
			fake.AssertNotSent(func(r *httpclienttest.Request) bool { return r.Method == "DELETE" || r.Method == "POST" })
		})
	}
}

func TestReindexBulkFailureOnlyDropsNewIndex(t *testing.T) {
	client := testapp.New(t)
	ctx := client.Context()
	if err := db.Table("products").Insert(ctx, db.Values{"name": "Apple", "price": 10, "active": true, "private": ""}); err != nil {
		t.Fatal(err)
	}
	ack := httpclienttest.Text(`{"acknowledged":true}`)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		managedAlias(), primaryStats(42), ack, httpclienttest.Status(200),
		httpclienttest.Text(`{"items":[{"index":{"status":400,"error":{"type":"mapper_parsing_exception"}}}]}`), ack,
	))
	_, err := opensearch.Reindex(ctx, "Product")
	if err == nil || !strings.Contains(err.Error(), "mapper_parsing_exception") {
		t.Fatalf("import error = %v", err)
	}
	fake.AssertSentCount(6)
	req := fake.Sent()
	next := req[2].URL
	if strings.HasSuffix(next, oldIndex) || !strings.HasPrefix(req[4].URL, next+"/_bulk?") || req[5].Method != "DELETE" || req[5].URL != next {
		t.Fatalf("created %s, bulk %s, cleanup %s %s", next, req[4].URL, req[5].Method, req[5].URL)
	}
}

func TestReindexRecovery(t *testing.T) {
	ack := httpclienttest.Text(`{"acknowledged":true}`)
	refreshed := httpclienttest.Text(`{"_shards":{"failed":0}}`)
	counted := httpclienttest.Text(`{"count":0,"_shards":{"failed":0}}`)
	settings := httpclienttest.Text(`{"` + oldIndex + `":{"settings":{"index.number_of_shards":"1"}}}`)
	const (
		refresh = iota
		count
		readSettings
		block
		verify
		swap
	)
	success := []httpclienttest.Answer{refreshed, counted, settings, ack, primaryStats(42), ack}
	for _, tc := range []struct {
		name    string
		step    int
		failure httpclienttest.Answer
		want    string
	}{
		{"refresh", refresh, httpclienttest.Status(503), "HTTP 503"},
		{"count", count, httpclienttest.Status(403), "HTTP 403"},
		{"malformed count", count, httpclienttest.Text("{"), "json"},
		{"missing shard status", count, httpclienttest.Text(`{"count":0}`), "unable to verify"},
		{"settings", readSettings, httpclienttest.Status(503), "HTTP 503"},
		{"unknown shard count", readSettings, httpclienttest.Text(`{"` + oldIndex + `":{"settings":{}}}`), "missing primary shards"},
		{"missing shard", readSettings, httpclienttest.Text(`{"` + oldIndex + `":{"settings":{"index.number_of_shards":"2"}}}`), "missing primary shards"},
		{"already blocked", readSettings, httpclienttest.Text(`{"` + oldIndex + `":{"settings":{"index.number_of_shards":"1","index.blocks.write":"true"}}}`), "already write-blocked"},
		{"block failed", block, httpclienttest.Status(403), "HTTP 403"},
		{"writes pending", block, httpclienttest.Text(`{"acknowledged":true,"shards_acknowledged":false}`), "could not drain writes"},
		{"verify", verify, httpclienttest.Status(503), "HTTP 503"},
		{"swap response lost", swap, httpclienttest.FailedConnection(), "check alias"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testapp.New(t)
			replies := []httpclienttest.Answer{managedAlias(), primaryStats(42), ack}
			replies = append(replies, success[:tc.step]...)
			replies = append(replies, tc.failure)
			restoreAt := len(replies)
			if tc.step >= block {
				replies = append(replies, ack)
			}
			if tc.step < swap {
				replies = append(replies, ack)
			}
			fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(replies...))
			result, err := opensearch.Reindex(client.Context(), "Product")
			if err == nil || !strings.Contains(err.Error(), tc.want) || result.Current != "" {
				t.Fatalf("result = %+v, error = %v, want %s", result, err, tc.want)
			}
			fake.AssertSentCount(len(replies))
			req := fake.Sent()
			if tc.step >= block {
				restore := req[restoreAt]
				if restore.Method != "PUT" || !strings.HasSuffix(restore.URL, oldIndex+"/_settings") || !strings.Contains(string(restore.Body), `"blocks.write":null`) {
					t.Fatalf("missing write restoration: %s %s", restore.URL, restore.Body)
				}
			}
			if tc.step == swap {
				fake.AssertSent(func(r *httpclienttest.Request) bool { return strings.HasSuffix(r.URL, "/_aliases") })
				fake.AssertNotSent(func(r *httpclienttest.Request) bool { return r.Method == "DELETE" })
				return
			}
			fake.AssertNotSent(func(r *httpclienttest.Request) bool { return strings.HasSuffix(r.URL, "/_aliases") })
			last := req[len(req)-1]
			if last.Method != "DELETE" || last.URL != req[2].URL || strings.HasSuffix(last.URL, oldIndex) {
				t.Fatalf("unexpected cleanup %s %s", last.Method, last.URL)
			}
		})
	}
}

func TestReindexCommand(t *testing.T) {
	client := testapp.New(t)
	ack := httpclienttest.Text(`{"acknowledged":true}`)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		managedAlias(), primaryStats(42), ack, httpclienttest.Text(`{"_shards":{"failed":0}}`),
		httpclienttest.Text(`{"count":0,"_shards":{"failed":0}}`), httpclienttest.Text(`{"`+oldIndex+`":{"settings":{"index.number_of_shards":"1"}}}`),
		ack, primaryStats(42), ack, ack,
	))
	client.Command("help opensearch:reindex").AssertSuccessful().AssertOutputContains("Rebuild a searchable model")
	client.Command("opensearch:reindex Product").AssertSuccessful().AssertErrorOutputContains("Reindexed 0 rows").AssertErrorOutputContains(oldIndex)
	fake.AssertSentCount(10)
	req := fake.Sent()
	if req[8].Method != "POST" || !strings.HasSuffix(req[8].URL, "/_aliases") || !strings.Contains(string(req[8].Body), oldIndex) {
		t.Fatalf("unexpected alias swap %s %s", req[8].URL, req[8].Body)
	}
	fake.AssertNotSent(func(r *httpclienttest.Request) bool { return r.Method == "DELETE" })
}

type EmbeddedProduct testapp.Product

func (EmbeddedProduct) SearchIndex() string            { return "products" }
func (EmbeddedProduct) SearchEmbeddingDimensions() int { return 64 }

func TestReindexRejectsEmbeddings(t *testing.T) {
	client := testapp.New(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Searchable = []any{EmbeddedProduct{}}
	}))
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(managedAlias(), primaryStats(42)))
	_, err := opensearch.Reindex(client.Context(), "EmbeddedProduct")
	if err == nil || !strings.Contains(err.Error(), "unsupported embeddings") {
		t.Fatalf("expected unsupported embedding model error, got %v", err)
	}
	fake.AssertNotSent(func(r *httpclienttest.Request) bool { return r.Method != "GET" })
}
