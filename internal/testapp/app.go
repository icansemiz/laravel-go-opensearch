// Package testapp shares a SQLite-backed Laravel application across package and integration tests.
package testapp

import (
	"context"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/factory"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/icansemiz/laravel-go-opensearch"
)

type Product struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name" search:"text,weight=3,filterable,sortable"`
	Category *string `json:"category" search:"filterable"`
	Price    int64   `json:"price" search:"filterable,sortable"`
	Active   bool    `json:"active" search:"filterable"`
	Private  string  `json:"private"`
}

var Products = factory.New(func(fake *factory.Faker) Product {
	return Product{Name: "Red apple", Price: 50, Active: true, Private: "inventory notes"}
})

func createProducts(ctx context.Context) error {
	return schema.Create(ctx, "products", func(table *schema.Blueprint) {
		table.ID()
		table.String("name")
		table.String("category").Nullable()
		table.Integer("price")
		table.Boolean("active")
		table.String("private")
	})
}

func New(t *testing.T, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	with = append([]laraveltest.Option{
		laraveltest.Env(map[string]string{
			"DATABASE_URL":                "sqlite::memory:",
			"SEARCH_ENGINE":               "opensearch",
			"SEARCH_QUEUE":                "false",
			"SEARCH_PREFIX":               "tests_",
			"OPENSEARCH_HOST":             "https://search.test/proxy/",
			"OPENSEARCH_USERNAME":         "",
			"OPENSEARCH_PASSWORD":         "",
			"OPENSEARCH_REFRESH":          "true",
			"OPENSEARCH_TIMEOUT":          "30s",
			"OPENSEARCH_SHARDS":           "",
			"OPENSEARCH_REPLICAS":         "",
			"OPENSEARCH_REFRESH_INTERVAL": "",
		}),
		laraveltest.RefreshDatabase,
	}, with...)
	return laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: []db.Migration{{Name: "create_products", Run: createProducts}},
		Packages:   []laravel.Package{opensearch.New()},
		Searchable: []any{Product{}},
	}, with...)
}
