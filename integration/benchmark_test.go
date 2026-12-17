//go:build benchmark

package integration_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/pagination"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func indexMillionProducts(t *testing.T, client *laraveltest.Client, name string) {
	t.Helper()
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
	client.Command("search:index Product").AssertSuccessful()
	api := liveAPI()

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
}

func productSearch(ctx context.Context, brand int) (time.Duration, error) {
	terms := fmt.Sprintf("Brand%03d Mod", brand)
	q := search.Query[testapp.Product](terms).
		WhereEq("active", true).WhereGe("price", 500).Limit(20)
	start := time.Now()
	items, err := q.Get(ctx)
	elapsed := time.Since(start)
	if err != nil {
		return elapsed, err
	}
	if len(items) != 20 {
		return elapsed, fmt.Errorf("%q returned %d models, want 20", terms, len(items))
	}
	seen := make(map[int64]bool, len(items))
	for _, item := range items {
		if seen[item.ID] || !item.Active || item.Price < 500 || !strings.HasPrefix(item.Name, terms) {
			return elapsed, fmt.Errorf("%q returned an unexpected or duplicate product %d", terms, item.ID)
		}
		seen[item.ID] = true
	}
	return elapsed, nil
}

func TestMillionProducts(t *testing.T) {
	client, name := liveApp(t, "false")
	defer func() { client.Command("search:delete-index Product").AssertSuccessful() }()
	indexMillionProducts(t, client, name)

	ctx := client.Context()
	var latency []time.Duration
	for i := -10; i < 100; i++ {
		d, err := productSearch(ctx, (i+100)%100)
		if err != nil {
			t.Fatalf("query %d: %v", i, err)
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

func TestMillionProductsConcurrent(t *testing.T) {
	client, name := liveApp(t, "false")
	defer func() { client.Command("search:delete-index Product").AssertSuccessful() }()
	indexMillionProducts(t, client, name)

	ctx := client.Context()
	runSearchLoad(t, ctx, "warmup", 1)
	for round := 1; round <= 3; round++ {
		runSearchLoad(t, ctx, fmt.Sprintf("round %d", round), 100)
	}
}

func runSearchLoad(t *testing.T, ctx context.Context, label string, perWorker int) {
	t.Helper()
	// Reserve time to remove the test index before the test binary times out.
	if deadline, ok := t.Deadline(); ok {
		reserve := min(30*time.Second, time.Until(deadline)/10)
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-reserve))
		defer cancel()
	}
	const workers = 100
	n := workers * perWorker
	latency := make([]time.Duration, n)
	failures := make([]error, n)

	var ready, done sync.WaitGroup
	ready.Add(workers)
	start := make(chan struct{})
	for worker := range workers {
		done.Go(func() {
			workerCtx := db.Concurrent(ctx)
			ready.Done()
			<-start
			for i := range perWorker {
				if workerCtx.Err() != nil {
					return
				}
				// Each worker starts with a different brand and owns its result slots.
				slot := worker*perWorker + i
				latency[slot], failures[slot] = productSearch(workerCtx, (worker+i)%100)
			}
		})
	}
	ready.Wait()
	finished := make(chan struct{})
	go func() {
		done.Wait()
		close(finished)
	}()
	begin := time.Now()
	close(start)
	select {
	case <-finished:
	case <-ctx.Done():
	}
	elapsed := time.Since(begin)
	if err := ctx.Err(); err != nil {
		t.Fatalf("%s: stopped before all workers finished: %v", label, err)
	}

	var first error
	failed := 0
	for _, err := range failures {
		if err != nil {
			failed++
			if first == nil {
				first = err
			}
		}
	}
	t.Logf("%s: %d workers, %d Get calls in %v, %d failed, %.2f successful queries/s",
		label, workers, n, elapsed, failed, float64(n-failed)/elapsed.Seconds())
	if failed > 0 {
		t.Fatalf("%s: first failure: %v", label, first)
	}
	slices.Sort(latency)
	t.Logf("%s: p50=%v p95=%v p99=%v", label, latency[n/2-1], latency[n*95/100-1], latency[n*99/100-1])
}
