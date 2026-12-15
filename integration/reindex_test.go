//go:build integration

package integration_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestLiveSettingsAndReindex(t *testing.T) {
	shards := 1
	client, name := liveApp(t, "true", laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Packages = []laravel.Package{opensearch.New(func(cfg *opensearch.Config) {
			cfg.Resolve = func(ctx context.Context, index string, cfg *opensearch.Config) error {
				cfg.Settings["number_of_shards"] = shards
				return nil
			}
		})}
	}))
	ctx := client.Context()
	engine := opensearch.From(ctx)
	defer func() { client.Command("search:delete-index Product").AssertSuccessful() }()
	client.Create(testapp.Products)
	client.AssertNothingReported()
	settings, err := engine.IndexSettings(ctx, name)
	if err != nil || settings["number_of_shards"] != 1 || settings["number_of_replicas"] != 0 {
		t.Fatalf("settings %v, %v", settings, err)
	}
	if err := engine.UpdateIndexSettings(ctx, name, opensearch.Settings{"refresh_interval": "3s"}); err != nil {
		t.Fatal(err)
	}
	settings, err = engine.IndexSettings(ctx, name)
	if err != nil || settings["refresh_interval"] != "3s" {
		t.Fatalf("dynamic update failed: %v, %v", settings, err)
	}
	if err := engine.UpdateIndexSettings(ctx, name, opensearch.Settings{"number_of_shards": 2}); !errors.Is(err, opensearch.ErrReindexRequired) {
		t.Fatalf("got %v", err)
	}
	if _, err := db.Exec(ctx, "UPDATE products SET name = ?", "Orange"); err != nil {
		t.Fatal(err)
	}
	shards = 2
	result, err := opensearch.Reindex(ctx, "Product")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Previous, name+"-v-") || !strings.HasPrefix(result.Current, name+"-v-") || result.Previous == result.Current || result.Rows != 1 {
		t.Fatalf("unexpected result %+v", result)
	}
	defer func() {
		if removed, err := engine.DeleteIndex(ctx, result.Previous); err != nil || !removed {
			t.Errorf("remove old generation: %t %v", removed, err)
		}
	}()
	settings, err = engine.IndexSettings(ctx, name)
	if err != nil || settings["number_of_shards"] != 2 {
		t.Fatalf("settings after rebuild %v, %v", settings, err)
	}
	if keys, err := search.Query[testapp.Product]("orange").Keys(ctx); err != nil || len(keys) != 1 {
		t.Fatalf("expected new document, got %v, %v", keys, err)
	}
	client.Create(testapp.Products)
	client.AssertNothingReported()
	if keys, err := search.Query[testapp.Product]("").Keys(ctx); err != nil || len(keys) != 2 {
		t.Fatalf("write through alias: %v, %v", keys, err)
	}
}
