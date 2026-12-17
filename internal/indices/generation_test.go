package indices_test

import (
	"reflect"
	"testing"

	"go.laravel.com/httpclienttest"

	"github.com/icansemiz/laravel-go-opensearch/internal/indices"
)

func TestManagedAliasOwnership(t *testing.T) {
	name := indices.Generation("catalog")
	ctx, m, _ := newManager(t,
		httpclienttest.Status(503), httpclienttest.Text("{"),
		httpclienttest.Text(`{"third_party":{"aliases":{"catalog":{"is_write_index":true}}}}`),
		httpclienttest.Text(`{"catalog":{}}`),
		httpclienttest.Text(`{"`+name+`":{"aliases":{"catalog":{"is_write_index":true,"filter":{"term":{"public":true}}}}}}`),
		httpclienttest.Text(`{"`+name+`":{"aliases":{"catalog":{"is_write_index":true},"other":{}}}}`),
		httpclienttest.Text(`{"catalog":{"aliases":{}}}`),
		httpclienttest.Text(`{"`+name+`":{"aliases":{"catalog":{"is_write_index":true}}}}`),
	)
	for _, want := range []string{"HTTP 503", "json", "external alias", "external alias", "external alias", "external alias"} {
		got, err := m.Current(ctx, "catalog")
		checkError(t, err, want)
		if got != "" {
			t.Fatalf("unsafe target %s", got)
		}
	}
	for _, want := range []string{"catalog", name} {
		if got, err := m.Current(ctx, "catalog"); err != nil || got != want {
			t.Fatalf("current = %q, want %q, error = %v", got, want, err)
		}
	}
}

func TestShardAndCountVerification(t *testing.T) {
	unavailable, bad := httpclienttest.Status(503), httpclienttest.Text("{")
	ctx, m, _ := newManager(t,
		unavailable, bad, httpclienttest.Text(`{"count":2}`), httpclienttest.Text(`{"count":2,"_shards":{"failed":1}}`), httpclienttest.Text(`{"count":2,"_shards":{"failed":0}}`),
		unavailable, bad, httpclienttest.Text(`{"indices":{}}`),
		httpclienttest.Text(`{"indices":{"catalog":{"shards":{
			"0":[
				{"routing":{"primary":false},"seq_no":{"max_seq_no":100}},
				{"routing":{"primary":true},"seq_no":{"max_seq_no":99}}
			],
			"1":[{"routing":{"primary":true},"seq_no":{"max_seq_no":-1}}]
		}}}}`),
	)
	for _, want := range []string{"HTTP 503", "json", "verify", "verify", ""} {
		checkError(t, m.VerifyCount(ctx, "catalog", 2), want)
	}
	for _, want := range []string{"HTTP 503", "json", "missing primary"} {
		_, err := m.Sequence(ctx, "catalog")
		checkError(t, err, want)
	}
	got, err := m.Sequence(ctx, "catalog")
	if err != nil || !reflect.DeepEqual(got, map[string]int64{"0": 99, "1": -1}) {
		t.Fatalf("primary sequence = %v, error = %v", got, err)
	}
}

func TestAtomicAliasSwap(t *testing.T) {
	ack := httpclienttest.Text(`{"acknowledged":true}`)
	ctx, m, fake := newManager(t,
		httpclienttest.Status(403),
		httpclienttest.Text(`{"acknowledged":true,"shards_acknowledged":false}`),
		ack, httpclienttest.FailedConnection(), ack,
	)
	for _, want := range []string{"HTTP 403", "could not drain", ""} {
		checkError(t, m.BlockWrites(ctx, "old"), want)
	}
	checkError(t, m.Swap(ctx, "catalog", "old", "new"), "check alias")
	checkError(t, m.Swap(ctx, "catalog", "old", "new"), "")
	req := fake.Sent()
	if len(req) != 5 || req[4].URL != "https://search.test/_aliases" || req[4].Method != "POST" {
		t.Fatalf("requests %v", req)
	}
	want := []any{
		object{"remove": object{"alias": "catalog", "index": "old", "must_exist": true}},
		object{"add": object{"alias": "catalog", "index": "new", "is_write_index": true}},
	}
	if got := req[4].Data()["actions"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("swap = %v, want %v", got, want)
	}
}
