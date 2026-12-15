package query

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"go.laravel.com/search"
)

func TestEncodeCursorRejectsMalformedJSON(t *testing.T) {
	token, err := encodeCursor([]json.RawMessage{json.RawMessage("50"), json.RawMessage("1e")})
	var syntax *json.SyntaxError
	if token != "" || !errors.As(err, &syntax) {
		t.Fatalf("expected a JSON syntax error without a token, got %q and %v", token, err)
	}
}

func TestCursorRoundTrip(t *testing.T) {
	index := &search.Index{Key: search.Field{Column: "id", Kind: search.Int}}
	page, err := NewCursor(1, "")
	if err != nil {
		t.Fatal(err)
	}
	hits := search.Hits{Keys: []string{"9007199254740993", "2"}}
	raw := []byte(`{"hits":{"hits":[{"sort":[9007199254740993]},{"sort":[2]}]}}`)
	if err := page.Finish(&hits, raw); err != nil || len(hits.Keys) != 1 || page.Next == "" {
		t.Fatalf("page %+v, err %v", page, err)
	}
	next, err := NewCursor(1, page.Next)
	if err != nil {
		t.Fatal(err)
	}
	params, err := Build(index, search.Request{}, next)
	if err != nil {
		t.Fatal(err)
	}
	values, err := json.Marshal(params["search_after"])
	if err != nil || string(values) != "[9007199254740993]" || params["from"] != nil {
		t.Fatalf("params = %v, err %v", params, err)
	}
	if err := next.Finish(&hits, raw); err != nil || next.Next != "" {
		t.Fatalf("unexpected final page %+v, %v", next, err)
	}
}

func TestCursorInvalidValues(t *testing.T) {
	for _, value := range []string{"[]", "[{}]", "[[1]]", "not JSON"} {
		if _, err := NewCursor(1, base64.RawURLEncoding.EncodeToString([]byte(value))); err == nil {
			t.Errorf("accepted cursor %s", value)
		}
	}
	page, err := NewCursor(1, base64.RawURLEncoding.EncodeToString([]byte("[1,2]")))
	if err != nil {
		t.Fatal(err)
	}
	for _, opts := range []object{nil, {"sort": true}} {
		if _, err := Build(&search.Index{}, search.Request{Options: opts}, page); err == nil {
			t.Errorf("accepted sort mismatch, options %v", opts)
		}
	}
	for _, data := range []string{"{", "{}", `{"hits":{"hits":[{"sort":[]}]}}`} {
		hits := search.Hits{Keys: []string{"1", "2"}}
		if err := page.Finish(&hits, []byte(data)); err == nil || len(hits.Keys) != 2 || page.Next != "" {
			t.Errorf("partial page after error for %s", data)
		}
	}
}
