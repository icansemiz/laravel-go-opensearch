package query_test

import (
	"reflect"
	"testing"

	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/query"
)

type object = map[string]any

var catalog = &search.Index{
	Name: "catalog", Key: search.Field{Column: "sku", Kind: search.String},
	Fields: []search.Field{{Column: "title", Match: search.FullText, Weight: 2, Sort: true}, {Column: "stock", Kind: search.Int, Filter: true}},
}

func TestRankingAndOrdering(t *testing.T) {
	params, err := query.Build(catalog, search.Request{Terms: "apple", Options: object{"min_score": 0.5}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []object{{"_score": "desc"}, {"sku": "desc"}}
	fields := params["query"].(object)["multi_match"].(object)["fields"]
	if !reflect.DeepEqual(params["sort"], want) || !reflect.DeepEqual(fields, []string{"title^2"}) || params["min_score"] != 0.5 {
		t.Fatalf("request = %v", params)
	}
	params, err = query.Build(catalog, search.Request{Orders: []search.Order{{Column: "title", Desc: true}, {Column: "sku"}}}, nil)
	if err != nil || !reflect.DeepEqual(params["sort"], []object{{"title.keyword": "desc"}, {"sku": "asc"}}) {
		t.Fatalf("request = %v, error = %v", params, err)
	}
}

func TestStockFilters(t *testing.T) {
	exists := object{"exists": object{"field": "stock"}}
	for _, tc := range []struct {
		op     search.Op
		value  any
		values []any
		want   object
	}{
		{search.Equal, nil, nil, object{"bool": object{"must_not": exists}}},
		{search.NotEqual, nil, nil, exists},
		{search.NotEqual, 0, nil, object{"bool": object{"filter": exists, "must_not": object{"term": object{"stock": 0}}}}},
		{search.In, nil, nil, object{"match_none": object{}}},
		{search.NotIn, nil, nil, object{"match_all": object{}}},
		{search.In, nil, []any{1, 2}, object{"terms": object{"stock": []any{1, 2}}}},
		{search.Greater, 0, nil, object{"range": object{"stock": object{"gt": 0}}}},
		{search.Greater, nil, nil, nil}, {search.In, nil, []any{nil}, nil}, {search.Op(99), nil, nil, nil},
	} {
		filter := search.Filter{Column: "stock", Op: tc.op, Value: tc.value, Values: tc.values}
		params, err := query.Build(catalog, search.Request{Filters: []search.Filter{filter}}, nil)
		if tc.want == nil {
			if err == nil {
				t.Errorf("accepted filter %+v", filter)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := params["query"].(object)["bool"].(object)["filter"]; !reflect.DeepEqual(got, []object{tc.want}) {
			t.Errorf("%+v: %v, want %v", filter, got, tc.want)
		}
	}
	if _, err := query.Build(catalog, search.Request{Mode: search.HybridSearch}, nil); err == nil {
		t.Error("accepted a hybrid request")
	}
}

func TestReadHits(t *testing.T) {
	raw := []byte(`{"hits":{"total":{"value":3,"relation":"eq"},"hits":[{"_id":"b"},{"_id":"a"}]},"took":5}`)
	hits, err := query.ReadHits(raw, true)
	if err != nil || !reflect.DeepEqual(hits.Keys, []string{"b", "a"}) || hits.Total != 3 || hits.Raw["took"] != float64(5) {
		t.Fatalf("hits = %+v, error = %v", hits, err)
	}
	for _, data := range []string{
		"{", "{}", `{"timed_out":true}`, `{"hits":{"hits":[]}}`,
		`{"hits":{"total":{"value":1,"relation":"eq"},"hits":[{}]}}`,
		`{"hits":{"total":{"value":3},"hits":[]}}`,
		`{"hits":{"total":{"value":-1,"relation":"eq"},"hits":[]}}`,
		`{"hits":{"total":{"value":1.5,"relation":"eq"},"hits":[]}}`,
		`{"terminated_early":true,"hits":{"total":{"value":3,"relation":"eq"},"hits":[]}}`,
	} {
		if _, err := query.ReadHits([]byte(data), true); err == nil {
			t.Errorf("accepted incomplete response %q", data)
		}
	}
}
