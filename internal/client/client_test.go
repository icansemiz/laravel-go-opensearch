package client_test

import (
	"errors"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/httpclient"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"

	"github.com/icansemiz/laravel-go-opensearch/internal/client"
)

func TestIndexRequests(t *testing.T) {
	app := laraveltest.New(t, laravel.Options{})
	fake := httpclienttest.New(app).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Status(404),
		httpclienttest.Text(`{"error":{"type":"resource_already_exists_exception"}}`).WithStatus(400),
		httpclienttest.Text(`{"error":{"type":"cluster_block_exception"}}`).WithStatus(403),
		httpclienttest.Status(404),
		httpclienttest.FailedConnection(),
		httpclienttest.Text(`{"acknowledged":true}`),
	))
	api := client.Client{HTTP: httpclient.BaseURL("https://search.test")}
	ctx := app.Context()
	if _, err := api.Index(ctx, "DELETE", "products,*", "", nil); err == nil {
		t.Fatal("multi-index request was accepted")
	}
	fake.AssertNothingSent()
	for _, tc := range []struct {
		method, suffix string
		body           any
		want           error
	}{
		{"HEAD", "", nil, client.ErrMissing},
		{"PUT", "", map[string]any{"settings": map[string]any{}}, client.ErrExists},
		{"POST", "/_bulk?refresh=false", []byte("{}\n"), client.ErrBlocked},
	} {
		if _, err := api.Index(ctx, tc.method, "products", tc.suffix, tc.body); !errors.Is(err, tc.want) {
			t.Fatalf("%s %s: %v, want %v", tc.method, tc.suffix, err, tc.want)
		}
	}
	for _, message := range []string{"HTTP 404", "GET /products/_alias"} {
		if _, err := api.Index(ctx, "GET", "products", "/_alias", nil); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("error = %v, want %s", err, message)
		}
	}
	reply, err := api.Index(ctx, "DELETE", "products", "", nil)
	if err := client.Acknowledged("products", reply, err); err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(6)
	r := fake.Sent()[2]
	if r.URL != "https://search.test/products/_bulk?refresh=false" || !r.HasHeader("Content-Type", "application/x-ndjson") {
		t.Fatalf("incorrect bulk request: %v", r)
	}
}

func TestAcknowledgementRequiresPositiveReply(t *testing.T) {
	if err := client.Acknowledged("products", nil, client.ErrMissing); !errors.Is(err, client.ErrMissing) {
		t.Fatalf("lost original error: %v", err)
	}
	for _, data := range []string{"{", "{}", `{"acknowledged":false}`} {
		if err := client.Acknowledged("products", []byte(data), nil); err == nil || !strings.Contains(err.Error(), "products") {
			t.Errorf("accepted %q: %v", data, err)
		}
	}
}
