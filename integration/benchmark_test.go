//go:build benchmark

package integration_test

import (
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/httpclient"
	"go.laravel.com/pagination"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestMillionProducts(t *testing.T) {
	client, name := liveApp(t, "false")
	ctx := client.Context()
	const count = 1_000_000
	// Seed outside the measurement and bypass model events to exercise search:import.
	_, err := db.Exec(ctx, `WITH RECURSIVE numbers(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM numbers WHERE n < ?
	)
	INSERT INTO products(id, name, category, price, active, private)
	SELECT n,printf('Brand%03d Model%04d Edition %d',n%100,(n/100)%10000,n),
		printf('Group%02d',(n/100)%40), 10+(n*31)%5000, n%7!=0, '' FROM numbers`, count)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { client.Command("search:delete-index Product").AssertSuccessful() }()
	client.Command("search:index Product").AssertSuccessful()
	api := httpclient.BaseURL(os.Getenv("OPENSEARCH_TEST_URL")).EnsureSuccessful()
	if username := os.Getenv("OPENSEARCH_TEST_USERNAME"); username != "" {
		api = api.BasicAuth(username, os.Getenv("OPENSEARCH_TEST_PASSWORD"))
	}

	started := time.Now()
	client.Command("search:import Product").AssertSuccessful()
	if _, err := api.Post(ctx, "/"+name+"/_refresh"); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(started)

	page, err := search.Query[testapp.Product]("").Paginate(ctx, pagination.Page{Number: 1, Size: 1})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total() != count {
		t.Fatalf("imported %d of %d products", page.Total(), count)
	}
	t.Logf("%d products in %v, %.0f products/s", count, elapsed, float64(count)/elapsed.Seconds())

	response, err := api.Get(ctx, "/"+name+"/_stats/store")
	if err != nil {
		t.Fatal(err)
	}
	stats, err := response.JSON[struct {
		All struct {
			Primaries struct {
				Store struct {
					Bytes int64 `json:"size_in_bytes"`
				} `json:"store"`
			} `json:"primaries"`
		} `json:"_all"`
	}]()
	if err != nil || stats.All.Primaries.Store.Bytes == 0 {
		t.Fatalf("reading store size: %v", err)
	}
	t.Logf("primary store %.2f MiB", float64(stats.All.Primaries.Store.Bytes)/(1<<20))

	var latency []time.Duration
	for i := -10; i < 100; i++ {
		q := search.Query[testapp.Product](fmt.Sprintf("Brand%03d Mod", (i+100)%100)).
			WhereEq("active", true).WhereGe("price", 500).Limit(20)
		begin := time.Now()
		items, err := q.Get(ctx)
		d := time.Since(begin)
		if err != nil || len(items) != 20 {
			t.Fatalf("query %d: %d results, %v", i, len(items), err)
		}
		if i >= 0 {
			latency = append(latency, d)
		}
	}
	slices.Sort(latency)
	t.Logf("100 sequential Get queries with 20 models: p50=%v p95=%v p99=%v", latency[49], latency[94], latency[98])

	var cursor string
	var seen int64
	for i := 0; i < 11; i++ {
		next, err := opensearch.CursorPaginate(ctx, search.Query[testapp.Product]("").OrderBy("id"), 1000, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if len(next.Items) != 1000 || next.Next == "" {
			t.Fatalf("short cursor page %d", i)
		}
		for _, p := range next.Items {
			seen++
			if p.ID != seen {
				t.Fatalf("cursor reached %d, want %d", p.ID, seen)
			}
		}
		cursor = next.Next
	}
	t.Logf("verified %d sequential IDs across the 10,000 result window", seen)
}
