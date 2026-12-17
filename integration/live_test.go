//go:build integration || benchmark

package integration_test

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"go.laravel.com/config"
	"go.laravel.com/httpclient"
	"go.laravel.com/laraveltest"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func liveApp(t *testing.T, refresh string, options ...laraveltest.Option) (*laraveltest.Client, string) {
	t.Helper()
	host := os.Getenv("OPENSEARCH_TEST_URL")
	if host == "" {
		t.Fatal("set OPENSEARCH_TEST_URL to a local OpenSearch instance")
	}
	random := make([]byte, 12)
	_, _ = rand.Read(random)
	prefix := "laravel_go_test_" + hex.EncodeToString(random) + "_"
	client := testapp.New(t, append([]laraveltest.Option{laraveltest.Env(map[string]string{
		"OPENSEARCH_HOST":             host,
		"OPENSEARCH_USERNAME":         os.Getenv("OPENSEARCH_TEST_USERNAME"),
		"OPENSEARCH_PASSWORD":         os.Getenv("OPENSEARCH_TEST_PASSWORD"),
		"SEARCH_PREFIX":               prefix,
		"OPENSEARCH_SHARDS":           "1",
		"OPENSEARCH_REPLICAS":         "0",
		"OPENSEARCH_REFRESH":          refresh,
		"OPENSEARCH_REFRESH_INTERVAL": "1s",
	})}, options...)...)
	ctx := client.Context()
	if config.From(ctx).Search.Prefix != prefix {
		t.Fatal("expected a unique search prefix")
	}
	all := search.Query[testapp.Product]("")
	if raw, err := all.Raw(ctx); err != nil || raw != nil {
		t.Fatalf("expected a missing test index before starting, got %v, %v", raw, err)
	}
	t.Logf("Using temporary index %sproducts", prefix)
	return client, prefix + "products"
}

func liveAPI() *httpclient.Client {
	api := httpclient.BaseURL(os.Getenv("OPENSEARCH_TEST_URL")).EnsureSuccessful()
	if username := os.Getenv("OPENSEARCH_TEST_USERNAME"); username != "" {
		api = api.BasicAuth(username, os.Getenv("OPENSEARCH_TEST_PASSWORD"))
	}
	return api
}
