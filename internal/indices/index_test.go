package indices_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/httpclient"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/client"
	"github.com/icansemiz/laravel-go-opensearch/internal/indices"
)

type object = map[string]any

func newManager(t *testing.T, answers ...httpclienttest.Answer) (context.Context, indices.Manager, *httpclienttest.Fake) {
	t.Helper()
	app := laraveltest.New(t, laravel.Options{})
	fake := httpclienttest.New(app).Respond("*", httpclienttest.NewSequence(answers...))
	manager := indices.Manager{API: &client.Client{HTTP: httpclient.BaseURL("https://search.test")}}
	return app.Context(), manager, fake
}

func TestMappingOnCreateAndUpdate(t *testing.T) {
	ack := httpclienttest.Text(`{"acknowledged":true}`)
	ctx, m, fake := newManager(t, ack, ack)
	m.Settings = object{"number_of_shards": 2}
	index := &search.Index{
		Name: "catalog", Key: search.Field{Column: "sku", Kind: search.String},
		Fields: []search.Field{
			{Column: "title", Match: search.FullText, Filter: true},
			{Column: "stock", Kind: search.Int},
			{Column: "price", Kind: search.Float},
			{Column: "active", Kind: search.Bool},
		},
	}
	for _, bad := range []*search.Index{{Name: strings.Repeat("x", 237)}, {Name: "*"}, {Name: "catalog", Dimensions: 2}} {
		if err := m.Create(ctx, bad, "catalog", true); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	name := indices.Generation(index.Name)
	if err := m.Create(ctx, index, name, true); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateMapping(ctx, index.Name, index); err != nil {
		t.Fatal(err)
	}
	req := fake.Sent()
	if len(req) != 2 || !strings.HasSuffix(req[0].URL, "/"+name) || !strings.HasSuffix(req[1].URL, "/catalog/_mapping") {
		t.Fatalf("requests %v", req)
	}
	payload := req[0].Data()
	if !reflect.DeepEqual(payload["mappings"], req[1].Data()) ||
		payload["settings"].(object)["number_of_shards"] != float64(2) ||
		payload["aliases"].(object)["catalog"].(object)["is_write_index"] != true {
		t.Fatalf("create = %v", payload)
	}
	want := object{
		"sku":    object{"type": "keyword"},
		"title":  object{"type": "text", "fields": object{"keyword": object{"type": "keyword"}}},
		"stock":  object{"type": "long"},
		"price":  object{"type": "double"},
		"active": object{"type": "boolean"},
	}
	if got := req[1].Data()["properties"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("properties %v, want %v", got, want)
	}
}

func TestFlushResponses(t *testing.T) {
	missing := httpclienttest.Text(`{"error":{"type":"index_not_found_exception"}}`).WithStatus(404)
	denied := httpclienttest.Status(403)
	bad := httpclienttest.Text("{")
	ctx, m, _ := newManager(t,
		denied, bad, httpclienttest.Text(`{"_shards":{}}`), httpclienttest.Text(`{"_shards":{"failed":1}}`), httpclienttest.Text(`{"_shards":{"failed":0}}`),
		denied, bad, httpclienttest.Text(`{"deleted":1,"timed_out":true}`), httpclienttest.Text(`{"total":3,"deleted":1}`),
		missing, httpclienttest.Text(`{"total":0,"deleted":0}`),
		missing, httpclienttest.Text(`{"acknowledged":true}`),
	)
	index := &search.Index{Name: "catalog"}
	for _, want := range []string{"HTTP 403", "invalid refresh", "missing shard status", "failed on 1", ""} {
		checkError(t, m.RefreshIndex(ctx, index.Name), want)
	}
	for _, want := range []string{"HTTP 403", "invalid delete-by-query", "incomplete flush", "deleted 1 of 3", "", ""} {
		checkError(t, m.DeleteAll(ctx, index.Name), want)
	}
	for _, want := range []bool{false, true} {
		if removed, err := m.Drop(ctx, index.Name); err != nil || removed != want {
			t.Fatalf("removed=%t, want=%t, error=%v", removed, want, err)
		}
	}
}

func checkError(t *testing.T, err error, want string) {
	t.Helper()
	if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}
