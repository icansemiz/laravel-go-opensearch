//go:build integration

package integration_test

import (
	"context"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/pagination"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestOpenSearchIntegration(t *testing.T) {
	client, _ := liveApp(t, "true")
	ctx := client.Context()
	all := search.Query[testapp.Product]("")
	defer func() {
		client.Command("search:delete-index Product").AssertSuccessful()
	}()

	assertCount := func(q *search.Builder[testapp.Product], count int) {
		t.Helper()
		keys, err := q.Keys(ctx)
		if err != nil || len(keys) != count {
			t.Fatalf("got keys %v, error %v, want %d hits", keys, err, count)
		}
	}
	assertCount(all, 0)
	client.Command("search:flush Product").AssertSuccessful()

	first := client.Create(testapp.Products, func(p *testapp.Product) { p.Category = new("Fruit") })
	client.AssertNothingReported()
	assertCount(search.Query[testapp.Product]("red ap"), 1)
	client.Command("search:index Product").AssertSuccessful()
	client.Command("search:index Product").AssertSuccessful()

	second := client.Create(testapp.Products, func(p *testapp.Product) { p.Name = "Green apple" })
	pear := client.Create(testapp.Products, func(p *testapp.Product) { p.Name, p.Active, p.Price = "Pear", false, 80 })
	client.AssertNothingReported()

	apples := search.Query[testapp.Product]("app").WhereEq("active", true).WhereGe("price", 50).
		WhereLt("price", 80).OrderBy("price")
	page, err := apples.Paginate(ctx, pagination.Page{Number: 2, Size: 1})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total() != 2 || len(page.Items()) != 1 || page.Items()[0].ID != first.ID {
		t.Fatalf("page 2 = %v of %d, want the older of two apples", page.Items(), page.Total())
	}

	// Both apples have the same price, so the model key must break the tie.
	start, err := opensearch.CursorPaginate(ctx, apples, 1, "")
	if err != nil || len(start.Items) != 1 || start.Items[0].ID != second.ID || start.Next == "" {
		t.Fatalf("first cursor page = %+v, error = %v", start, err)
	}
	end, err := opensearch.CursorPaginate(ctx, apples, 1, start.Next)
	if err != nil || len(end.Items) != 1 || end.Items[0].ID != first.ID || end.Next != "" {
		t.Fatalf("last cursor page = %+v, error = %v", end, err)
	}

	assertCount(all.WhereEqIf(true, "active", false), 1)
	assertCount(all.WhereEqIf(false, "active", false), 3)
	assertCount(all.WhereEq("name", "Red apple"), 1)
	assertCount(all.WhereEq("name", "red apple"), 0)
	assertCount(all.WhereIn("id", []int64{first.ID, second.ID}).WhereNotIn("name", []string{"Green apple"}), 1)
	assertCount(all.WhereEq("category", nil), 2)
	assertCount(all.WhereNe("category", nil), 1)
	assertCount(all.WhereNe("category", "Fruit"), 0)
	assertCount(all.WhereGt("price", 50).WhereLe("price", 80), 1)
	assertCount(all.WhereIn("id", []int64{}), 0)
	assertCount(all.WhereNotIn("id", []int64{}), 3)
	raw, err := all.Options(map[string]any{
		"size": 0, "aggs": map[string]any{"by_name": map[string]any{"terms": map[string]any{"field": "name.keyword"}}},
	}).Raw(ctx)
	if err != nil || raw["aggregations"] == nil {
		t.Fatalf("aggregations = %v, err = %v", raw, err)
	}

	if err := model.Update(ctx, &first, db.Values{"name": "Orange"}); err != nil {
		t.Fatal(err)
	}
	if err := model.Delete(ctx, &second); err != nil {
		t.Fatal(err)
	}
	client.AssertNothingReported()
	assertCount(apples, 0)
	assertCount(search.Query[testapp.Product]("Orange"), 1)

	client.Command("search:flush Product").AssertSuccessful()
	assertCount(all, 0)
	client.Command("search:import Product").AssertSuccessful()
	assertCount(all, 2)
	if _, err := db.Exec(ctx, "DELETE FROM products WHERE id = ?", pear.ID); err != nil {
		t.Fatal(err)
	}
	if err := search.Sync(ctx, testapp.Product{ID: pear.ID}); err != nil {
		t.Fatal(err)
	}
	assertCount(all, 1)
	client.Command("search:import Product --fresh").AssertSuccessful()
	assertCount(all, 1)
	client.Command("search:delete-index Product").AssertSuccessful()
	if err := model.Delete(ctx, &first); err != nil {
		t.Fatal(err)
	}
	client.AssertNothingReported()
	if raw, err := all.Raw(ctx); err != nil || raw != nil {
		t.Fatalf("expected a missing test index after deletion, got %v, %v", raw, err)
	}
}

func TestSharedAliasPreservesBothIndexes(t *testing.T) {
	client, alias := liveApp(t, "true")
	ctx, api := client.Context(), liveAPI()
	targets := []string{alias + "-one", alias + "-two"}
	for _, name := range targets {
		_, err := api.JSON(map[string]any{
			"settings": map[string]int{"number_of_shards": 1, "number_of_replicas": 0},
			"aliases":  map[string]any{alias: map[string]any{}},
		}).Put(ctx, "/"+name)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := api.Delete(context.WithoutCancel(ctx), "/"+name); err != nil {
				t.Errorf("removing %s: %v", name, err)
			}
		}()
		if _, err := api.JSON(map[string]int{"id": 1}).Put(ctx, "/"+name+"/_doc/1?refresh=true"); err != nil {
			t.Fatal(err)
		}
	}
	for _, cmd := range []string{"search:flush Product", "search:import Product --fresh", "search:index Product"} {
		client.Command(cmd).AssertFailed().AssertErrorOutputContains("ambiguous or external alias")
	}
	for _, name := range targets {
		result, err := api.GetJSON[struct {
			Count int `json:"count"`
		}](ctx, "/"+name+"/_count")
		if err != nil || result.Count != 1 {
			t.Errorf("%s should still contain one document, got %v, %v", name, result, err)
		}
	}
}
