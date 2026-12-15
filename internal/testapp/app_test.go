package testapp_test

import (
	"fmt"
	"strings"
	"testing"

	"go.laravel.com/httpclienttest"

	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestModelSync(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Status(404),
		httpclienttest.Text(`{"acknowledged":true}`),
		httpclienttest.Text(`{"items":[{"index":{"status":201}}]}`),
	))

	product := client.Create(testapp.Products)
	client.AssertNothingReported()
	fake.AssertSentCount(3)
	requests := fake.Sent()
	if requests[0].Method != "HEAD" || requests[1].Method != "PUT" {
		t.Fatal("expected automatic index creation")
	}
	bulk := requests[2]
	want := fmt.Sprintf("{\"index\":{\"_id\":\"%d\"}}\n", product.ID)
	if bulk.Method != "POST" || bulk.URL != "https://search.test/proxy/tests_products/_bulk?refresh=true" ||
		!bulk.HasHeader("Content-Type", "application/x-ndjson") || !strings.HasPrefix(string(bulk.Body), want) ||
		strings.Contains(string(bulk.Body), product.Private) || !strings.HasSuffix(string(bulk.Body), "\n") {
		t.Fatalf("unexpected bulk request %s %s", bulk.URL, bulk.Body)
	}
}
