package opensearch_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch"
	"github.com/icansemiz/laravel-go-opensearch/internal/testapp"
)

func TestCursorUsesExactSortValues(t *testing.T) {
	client := testapp.New(t)
	ctx := client.Context()
	api := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Text(`{"hits":{"hits":[{"_id":"9007199254740993","sort":[50,9007199254740993]},{"_id":"12","sort":[50,12]}]}}`),
		httpclienttest.Text(`{"hits":{"hits":[{"_id":"12","sort":[50,12]}]}}`),
	))
	q := search.Query[testapp.Product]("").OrderBy("price")
	page, err := opensearch.CursorPaginate(ctx, q, 1, "")
	if err != nil || page.Next == "" {
		t.Fatalf("missing cursor: %+v %v", page, err)
	}
	last, err := opensearch.CursorPaginate(ctx, q, 1, page.Next)
	if err != nil || last.Next != "" {
		t.Fatalf("unexpected end: %+v %v", last, err)
	}
	api.AssertSentCount(2)
	body := string(api.Sent()[1].Body)
	if !strings.Contains(body, `"search_after":[50,9007199254740993]`) || strings.Contains(body, `"from"`) {
		t.Fatalf("unexpected cursor request: %s", body)
	}
}

func TestCursorRejectsInvalidInput(t *testing.T) {
	client := testapp.New(t)
	fake := httpclienttest.New(client)
	q := search.Query[testapp.Product]("")
	for _, s := range []string{"[]", "[{}]", "[10,12]", "null", "not json"} {
		if _, err := opensearch.CursorPaginate(client.Context(), q, 20, base64.RawURLEncoding.EncodeToString([]byte(s))); err == nil {
			t.Errorf("accepted cursor %s", s)
		}
	}
	for _, s := range []string{"size", "sort", "search_after", "from"} {
		if _, err := opensearch.CursorPaginate(client.Context(), q.Options(map[string]any{s: 1}), 20, ""); err == nil {
			t.Errorf("accepted override %s", s)
		}
	}
	fake.AssertNothingSent()
}

func TestCursorBoundsAndEngine(t *testing.T) {
	client := testapp.New(t, laraveltest.Env(map[string]string{"SEARCH_ENGINE": "database"}))
	for _, tc := range []struct {
		size int
		want string
	}{
		{0, "cursor size"}, {10000, "cursor size"}, {1, "SEARCH_ENGINE=opensearch"},
	} {
		_, err := opensearch.CursorPaginate(client.Context(), search.Query[testapp.Product](""), tc.size, "")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("size %d: %v, want %s", tc.size, err, tc.want)
		}
	}
}

func TestCursorRequiresSortValues(t *testing.T) {
	client := testapp.New(t)
	httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(
		httpclienttest.Text(`{"hits":{"hits":[{"_id":"1"},{"_id":"2"}]}}`),
		httpclienttest.Text(`{"hits":{"hits":[{"_id":"1","sort":"invalid"},{"_id":"2"}]}}`),
		httpclienttest.Text(`{"hits":{"hits":[{"_id":"1","sort":[{}]},{"_id":"2"}]}}`),
		httpclienttest.Text(`{"hits":{"hits":[{"_id":"1","sort":[1]},{"_id":"2"}]},"HITS":{"hits":[]}}`),
	))
	for _, want := range []string{"missing cursor sort values", "sort", "invalid cursor sort value", "missing cursor hit"} {
		page, err := opensearch.CursorPaginate(client.Context(), search.Query[testapp.Product](""), 1, "")
		if err == nil || !strings.Contains(err.Error(), want) || page.Next != "" {
			t.Errorf("page = %+v, error = %v, want %s", page, err, want)
		}
	}
}
