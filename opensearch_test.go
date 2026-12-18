package opensearch_test

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestLaravelSearch(t *testing.T) {
	client := testapp.New(t, laraveltest.Env(map[string]string{
		"OPENSEARCH_USERNAME": "test", "OPENSEARCH_PASSWORD": "secret",
	}))
	fake := httpclienttest.New(client).PreventStrayRequests().
		Respond("https://search.test/proxy/tests_products/_search",
			httpclienttest.Text(`{"hits":{"hits":[{"_id":"42"},{"_id":"7"}]}}`))

	keys, err := search.Query[testapp.Product]("Red app").
		WhereEqIf(true, "active", false).WhereEqIf(false, "category", "Fruit").
		WhereGe("price", 10).OrderBy("name").Limit(5).Keys(client.Context())
	if err != nil || !reflect.DeepEqual(keys, []any{int64(42), int64(7)}) {
		t.Fatalf("keys = %v, err = %v", keys, err)
	}

	fake.AssertSentCount(1)
	req := fake.Sent()[0]
	if req.Method != "POST" || !req.HasHeader("Authorization", "Basic dGVzdDpzZWNyZXQ=") {
		t.Fatal("expected an authenticated POST")
	}
	want := map[string]any{
		"query": map[string]any{"bool": map[string]any{
			"must": map[string]any{"multi_match": map[string]any{
				"query": "Red app", "fields": []any{"name^3"}, "type": "bool_prefix", "operator": "and",
			}},
			"filter": []any{
				map[string]any{"term": map[string]any{"active": false}},
				map[string]any{"range": map[string]any{"price": map[string]any{"gte": float64(10)}}},
			},
		}},
		"sort": []any{map[string]any{"name.keyword": "asc"}, map[string]any{"id": "desc"}},
		"from": float64(0), "size": float64(5), "track_total_hits": false, "_source": false,
	}
	if !reflect.DeepEqual(req.Data(), want) {
		t.Fatalf("unexpected request %s", req.Body)
	}
}

func TestSearchSortsByTimestampAndKey(t *testing.T) {
	type Article struct {
		model.Model

		ID        int64     `json:"id"`
		Title     string    `json:"title" search:"text"`
		CreatedAt time.Time `json:"created_at" search:"sortable"`
	}
	client := testapp.New(t, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.Searchable = []any{Article{}}
	}))
	fake := httpclienttest.New(client).Respond("*", httpclienttest.Text(`{"hits":{"hits":[]}}`))
	articles := search.Query[Article]("")
	for i, test := range []struct {
		query     *search.Builder[Article]
		direction string
	}{
		{articles.Latest(), "desc"},
		{articles.Oldest(), "asc"},
	} {
		if _, err := test.query.Keys(client.Context()); err != nil {
			t.Fatal(err)
		}
		fake.AssertSentCount(i + 1)
		want := []any{map[string]any{"created_at": test.direction}, map[string]any{"id": "desc"}}
		if got := fake.Sent()[i].Data()["sort"]; !reflect.DeepEqual(got, want) {
			t.Errorf("sort = %v, want %v", got, want)
		}
	}
}

func TestInvalidPackageConfigurationFailsAtStartup(t *testing.T) {
	app, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(map[string]string{"OPENSEARCH_HOST": ":invalid"}),
		Packages: []laravel.Package{opensearch.New()},
	})
	if app != nil {
		defer app.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "OPENSEARCH_HOST") {
		t.Fatalf("startup error = %v", err)
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestTransportDoesNotFollowRedirects(t *testing.T) {
	client := testapp.New(t)
	calls := 0
	engine, err := opensearch.NewEngine(opensearch.Config{
		Host: "https://first.test", Username: "admin", Password: "private",
		Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Host != "first.test" {
				t.Fatalf("unexpected redirect to %s", req.URL)
			}
			return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {"https://other.test/"}}, Body: http.NoBody, Request: req}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = engine.IndexSettings(client.Context(), "products")
	if calls != 1 || err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Fatalf("requests = %d, error = %v", calls, err)
	}
}
