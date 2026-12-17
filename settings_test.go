package opensearch_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestIndexSettingsFromEnvironment(t *testing.T) {
	client := testapp.New(t, laraveltest.Env(map[string]string{
		"OPENSEARCH_SHARDS": "3", "OPENSEARCH_REPLICAS": "0", "OPENSEARCH_REFRESH_INTERVAL": "5s",
	}))
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Status(404), httpclienttest.Text(`{"acknowledged":true}`),
	))
	client.Command("search:index Product").AssertSuccessful()
	req := fake.Sent()[1]
	settings := req.Data()["settings"].(map[string]any)
	if settings["number_of_shards"] != float64(3) || settings["number_of_replicas"] != float64(0) ||
		settings["refresh_interval"] != "5s" || !strings.Contains(req.URL, "tests_products-v-") {
		t.Fatalf("unexpected index settings: %s %s", req.URL, req.Body)
	}
}

func TestRuntimeConfiguration(t *testing.T) {
	host := "https://first.test"
	calls := 0
	client := testapp.New(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Packages = []laravel.Package{opensearch.New(func(cfg *opensearch.Config) {
			cfg.Settings["analysis"] = map[string]any{"analyzer": map[string]any{}}
			cfg.Resolve = func(ctx context.Context, index string, cfg *opensearch.Config) error {
				calls++
				if index != "tests_products" {
					t.Fatalf("resolver got index %s", index)
				}
				cfg.Host = host
				cfg.Username = "tester"
				cfg.Password = "private"
				analyzers := cfg.Settings["analysis"].(map[string]any)["analyzer"].(map[string]any)
				if len(analyzers) != 0 {
					t.Fatal("previous operation mutated config")
				}
				analyzers["default"] = map[string]any{"type": "standard"}
				return nil
			}
		})}
	}))
	ctx := client.Context()
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Text(`{"hits":{"hits":[]}}`))
	q := search.Query[testapp.Product]("fruit")
	if _, err := q.Keys(ctx); err != nil {
		t.Fatal(err)
	}
	host = "https://second.test"
	if _, err := q.Keys(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || fake.Sent()[0].URL != "https://first.test/tests_products/_search" || fake.Sent()[1].URL != "https://second.test/tests_products/_search" {
		t.Fatal("expected runtime changes to be picked up by the same application")
	}
	cfg, err := opensearch.From(ctx).Configuration(ctx, "tests_products")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(cfg)
	if err != nil || cfg.Host != host || !cfg.HasPassword || cfg.Timeout != "30s" || strings.Contains(string(encoded), "private") {
		t.Fatalf("expected redacted config, err=%v", err)
	}
}

func TestConfigurationIsolatesNestedSettings(t *testing.T) {
	engine, err := opensearch.NewEngine(opensearch.Config{Settings: opensearch.Settings{
		"analysis.analyzer.default.filter": []string{"lowercase", "asciifolding"},
		"number_of_shards":                 2,
	}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		cfg, err := engine.Configuration(t.Context(), "products")
		if err != nil {
			t.Fatal(err)
		}
		filters := cfg.Settings["analysis.analyzer.default.filter"].([]any)
		if filters[0] != "lowercase" || cfg.Settings["number_of_shards"] != 2 {
			t.Fatalf("configuration leaked between calls: %v", cfg.Settings)
		}
		filters[0] = "changed"
		delete(cfg.Settings, "number_of_shards")
	}
}

func TestSettingsValidation(t *testing.T) {
	for _, settings := range []opensearch.Settings{
		{"refresh_interval": nil}, {"invalid": make(chan int)}, {"max_result_window": jsontext.Value("1e9999")},
		{"number_of_shards": 0}, {"number_of_replicas": -1}, {"number_of_shards": 2.5},
		{"index.number_of_shards": "3", "number_of_shards": 3}, {"index.*": nil}, {"index.index.number_of_shards": 1},
	} {
		if _, err := opensearch.NewEngine(opensearch.Config{Settings: settings}); err == nil {
			t.Errorf("accepted %v", settings)
		}
	}
	client := testapp.New(t)
	fake := httpclienttest.New(client)
	engine := opensearch.From(client.Context())
	err := engine.UpdateIndexSettings(client.Context(), "products", opensearch.Settings{"number_of_replicas": 0, "index.number_of_shards": 2})
	if !errors.Is(err, opensearch.ErrReindexRequired) {
		t.Fatalf("got %v", err)
	}
	if err := engine.UpdateIndexSettings(client.Context(), "products", opensearch.Settings{"index.index.number_of_shards": 2}); err == nil {
		t.Fatal("accepted a repeated index prefix")
	}
	fake.AssertNothingSent()
}

func TestUpdateIndexSettingsPinsManagedGeneration(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		managedAlias(), httpclienttest.Text(`{"acknowledged":true}`),
	))
	ctx := client.Context()
	if err := opensearch.From(ctx).UpdateIndexSettings(ctx, "tests_products", opensearch.Settings{"index.refresh_interval": nil}); err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(2)
	fake.AssertSent(func(r *httpclienttest.Request) bool {
		return r.Method == "PUT" && strings.HasSuffix(r.URL, "/"+oldIndex+"/_settings") &&
			string(r.Body) == `{"index":{"refresh_interval":null}}`
	})
}

func TestClusterAdministration(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Text(`{"persistent":{"example":"a"},"defaults":{"example":"b"}}`),
		httpclienttest.Text(`{"acknowledged":true}`),
	))
	ctx := client.Context()
	engine := opensearch.From(ctx)
	result, err := engine.ClusterSettings(ctx)
	if err != nil || result.Persistent["example"] != "a" || result.Defaults["example"] != "b" {
		t.Fatalf("got %v, %v", result, err)
	}
	if err := engine.UpdateClusterSettings(ctx, result); err == nil {
		t.Fatal("accepted read-only defaults")
	}
	if err := engine.UpdateClusterSettings(ctx, opensearch.ClusterSettings{Transient: opensearch.Settings{"example": nil}}); err != nil {
		t.Fatal(err)
	}
	fake.AssertSentCount(2)
	req := fake.Sent()[1]
	if req.Method != "PUT" || req.URL != "https://search.test/proxy/_cluster/settings" || string(req.Body) != `{"transient":{"example":null}}` {
		t.Fatalf("unexpected patch: %s %s", req.URL, req.Body)
	}
}

func TestDatabaseBackedSettings(t *testing.T) {
	client := testapp.New(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Migrations = append(options.Migrations, db.Migration{Name: "create_search_settings", Run: func(ctx context.Context) error {
			return schema.Create(ctx, "search_settings", func(table *schema.Blueprint) {
				table.String("index_name").Unique()
				table.Text("settings")
			})
		}})
		options.Packages = []laravel.Package{opensearch.New(func(cfg *opensearch.Config) {
			cfg.Resolve = func(ctx context.Context, index string, cfg *opensearch.Config) error {
				raw, err := db.Table("search_settings").WhereEq("index_name", index).Value[string](ctx, "settings")
				if err != nil {
					return err
				}
				return json.Unmarshal([]byte(raw), &cfg.Settings)
			}
		})}
	}))
	ctx := client.Context()
	const name = "tests_products"
	if err := db.Table("search_settings").Insert(ctx, db.Values{"index_name": name, "settings": `{"number_of_replicas":1}`}); err != nil {
		t.Fatal(err)
	}
	engine := opensearch.From(ctx)
	initial, err := engine.Configuration(ctx, name)
	if err != nil || initial.Settings["number_of_replicas"] != 1 {
		t.Fatalf("initial settings %v, %v", initial, err)
	}
	if _, err := db.Table("search_settings").WhereEq("index_name", name).Update(ctx, db.Values{"settings": `{"number_of_replicas":0,"max_result_window":15000}`}); err != nil {
		t.Fatal(err)
	}
	updated, err := engine.Configuration(ctx, name)
	if err != nil || updated.Settings["number_of_replicas"] != 0 || updated.Settings["max_result_window"] != float64(15000) {
		t.Fatalf("updated settings %v, %v", updated, err)
	}
}

func TestResolverFailureStopsEveryOperation(t *testing.T) {
	unavailable := errors.New("configuration store unavailable")
	client := testapp.New(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Packages = []laravel.Package{opensearch.New(func(cfg *opensearch.Config) {
			cfg.Resolve = func(context.Context, string, *opensearch.Config) error { return unavailable }
		})}
	}))
	fake := httpclienttest.New(client)
	ctx := client.Context()
	engine := opensearch.From(ctx)
	index := &search.Index{Name: "tests_products", Key: search.Field{Column: "id"}}
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, unavailable) {
			t.Errorf("error = %v, want resolver failure", err)
		}
	}
	check(engine.SyncIndex(ctx, index))
	check(engine.Upsert(ctx, index, []search.Document{{Values: map[string]any{"id": 1}}}))
	check(engine.Delete(ctx, index, []any{1}))
	check(engine.Flush(ctx, index))
	_, err := engine.DeleteIndex(ctx, index.Name)
	check(err)
	_, err = engine.Search(ctx, index, search.Request{})
	check(err)
	_, err = engine.Configuration(ctx, index.Name)
	check(err)
	_, err = engine.IndexSettings(ctx, index.Name)
	check(err)
	check(engine.UpdateIndexSettings(ctx, index.Name, opensearch.Settings{"number_of_replicas": 1}))
	_, err = engine.ClusterSettings(ctx)
	check(err)
	check(engine.UpdateClusterSettings(ctx, opensearch.ClusterSettings{Transient: opensearch.Settings{"cluster.max_shards_per_node": 100}}))
	_, err = opensearch.Reindex(ctx, "Product")
	check(err)
	fake.AssertNothingSent()
}

func TestSettingsReadFailures(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Text("{"),
		httpclienttest.Text(`{"a":{"settings":{}},"b":{"settings":{}}}`),
		httpclienttest.Status(403),
	))
	ctx := client.Context()
	engine := opensearch.From(ctx)
	for _, want := range []string{"invalid settings response", "exactly one index"} {
		if _, err := engine.IndexSettings(ctx, "products"); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %s", err, want)
		}
	}
	if _, err := engine.ClusterSettings(ctx); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("cluster settings: %v", err)
	}
	err := engine.UpdateClusterSettings(ctx, opensearch.ClusterSettings{Persistent: opensearch.Settings{"cluster.*": nil}})
	if err == nil || !strings.Contains(err.Error(), "individual cluster settings") {
		t.Fatalf("wildcard patch: %v", err)
	}
	fake.AssertSentCount(3)
}

func TestConflictingDefaultsDoNotReachResolver(t *testing.T) {
	called := false
	engine, err := opensearch.NewEngine(opensearch.Config{
		Settings: opensearch.Settings{"number_of_shards": 1, "index.index.number_of_shards": 3},
		Resolve:  func(context.Context, string, *opensearch.Config) error { called = true; return nil },
	})
	if err == nil {
		_, err = engine.Configuration(t.Context(), "products")
	}
	if err == nil || !strings.Contains(err.Error(), "number_of_shards") || called {
		t.Fatalf("conflicting defaults: resolver called = %t, error = %v", called, err)
	}
}
