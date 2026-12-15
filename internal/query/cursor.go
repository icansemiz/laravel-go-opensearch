package query

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"go.laravel.com/search"
)

type Cursor struct {
	size  int
	after []json.RawMessage
	Next  string
}

func NewCursor(size int, cursor string) (*Cursor, error) {
	page := Cursor{size: size}
	if cursor != "" {
		b, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(b, &page.after) != nil {
			return nil, errors.New("opensearch: invalid search cursor")
		}
		if err := validateSortValues(page.after); err != nil {
			return nil, err
		}
	}
	return &page, nil
}

func (page *Cursor) prepare(params object, request search.Request) error {
	for _, name := range []string{"from", "size", "sort", "search_after"} {
		if _, ok := request.Options[name]; ok {
			return fmt.Errorf("opensearch: cursor pagination controls %s", name)
		}
	}
	delete(params, "from")
	if len(page.after) > 0 {
		if len(page.after) != len(params["sort"].([]object)) {
			return errors.New("opensearch: cursor does not match the sort order")
		}
		params["search_after"] = page.after
	}
	return nil
}

func (page *Cursor) Finish(hits *search.Hits, body []byte) error {
	if len(hits.Keys) <= page.size {
		return nil
	}
	// Preserve numeric sort values verbatim, including IDs above 2^53.
	var reply struct {
		Hits struct {
			Rows []struct {
				Sort []json.RawMessage `json:"sort"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return err
	}
	if len(reply.Hits.Rows) < page.size {
		return errors.New("opensearch: missing cursor hit")
	}
	next, err := encodeCursor(reply.Hits.Rows[page.size-1].Sort)
	if err != nil {
		return err
	}
	page.Next = next
	hits.Keys = hits.Keys[:page.size]
	return nil
}

func validateSortValues(values []json.RawMessage) error {
	if len(values) == 0 {
		return errors.New("opensearch: missing cursor sort values")
	}
	for _, v := range values {
		if len(v) == 0 || v[0] == '[' || v[0] == '{' {
			return errors.New("opensearch: invalid cursor sort value")
		}
	}
	return nil
}

func encodeCursor(values []json.RawMessage) (string, error) {
	if err := validateSortValues(values); err != nil {
		return "", err
	}
	token, err := json.Marshal(values)
	if err != nil {
		return "", fmt.Errorf("opensearch: encoding cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(token), nil
}
