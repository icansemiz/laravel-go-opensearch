// Package bulk encodes OpenSearch NDJSON batches and checks each item in a reply.
package bulk

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/client"
)

type object = map[string]any

type Batch struct {
	action string
	data   []byte
	count  int
}

func EncodeDocuments(index *search.Index, documents []search.Document) (Batch, error) {
	var body bytes.Buffer
	for _, doc := range documents {
		// Laravel has already converted custom keys (such as UUIDs) to text.
		key := doc.Values[index.Key.Column]
		if key == nil {
			return Batch{}, fmt.Errorf("opensearch: document has no %s key", index.Key.Column)
		}
		if err := writeLine(&body, object{"index": object{"_id": fmt.Sprint(key)}}); err != nil {
			return Batch{}, err
		}
		if err := writeLine(&body, doc.Values); err != nil {
			return Batch{}, err
		}
	}
	return Batch{action: "index", data: body.Bytes(), count: len(documents)}, nil
}

func EncodeDeletes(keys []any) (Batch, error) {
	var body bytes.Buffer
	for _, key := range keys {
		if err := writeLine(&body, object{"delete": object{"_id": fmt.Sprint(key)}}); err != nil {
			return Batch{}, err
		}
	}
	return Batch{action: "delete", data: body.Bytes(), count: len(keys)}, nil
}

func writeLine(body *bytes.Buffer, value object) error {
	if err := json.MarshalWrite(body, value); err != nil {
		return fmt.Errorf("opensearch: encoding bulk request: %w", err)
	}
	body.WriteByte('\n')
	return nil
}

func (b Batch) Send(ctx context.Context, api *client.Client, name, refresh string) error {
	// A rebuild briefly blocks the old generation while it swaps the alias.
	// Retry only a fully blocked batch, never replay a partial success.
	for attempt := 0; ; attempt++ {
		err := b.send(ctx, api, name, refresh)
		if !errors.Is(err, client.ErrBlocked) || attempt == 5 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After((50 * time.Millisecond) << attempt):
		}
	}
}

func (b Batch) send(ctx context.Context, api *client.Client, name, refresh string) error {
	body, err := api.Index(ctx, "POST", name, "/_bulk?refresh="+refresh, b.data)
	if b.action == "delete" && err == client.ErrMissing {
		return nil
	}
	if err != nil {
		return err
	}

	return check(name, b.action, b.count, body)
}

type item struct {
	ID     string         `json:"_id"`
	Status int            `json:"status"`
	Result string         `json:"result"`
	Error  client.Failure `json:"error"`
}

func check(name, action string, count int, body []byte) error {
	// HTTP 200 can contain failed operations, including failures mid-batch.
	var result struct {
		Items []map[string]item `json:"items"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("opensearch: invalid bulk response: %w", err)
	}
	if len(result.Items) != count {
		return fmt.Errorf("opensearch: bulk %s returned %d results for %d documents", action, len(result.Items), count)
	}
	blocked := 0
	for i, item := range result.Items {
		op, ok := item[action]
		if !ok {
			return fmt.Errorf("opensearch: missing bulk %s result at position %d", action, i)
		}
		if action == "delete" && op.Status == 404 && (op.Result == "not_found" || op.Error.Type == "index_not_found_exception") {
			continue
		}
		if op.Error.Type == "cluster_block_exception" {
			blocked++
			continue
		}
		if op.Status < 200 || op.Status >= 300 || op.Error.Type != "" {
			return fmt.Errorf("opensearch: bulk %s %s/%s: HTTP %d %s %.300s", action, name, op.ID, op.Status, op.Error.Type, op.Error.Reason)
		}
	}
	if blocked == count {
		return fmt.Errorf("%w: %s", client.ErrBlocked, name)
	}
	if blocked > 0 {
		return fmt.Errorf("opensearch: %s blocked %d of %d bulk operations", name, blocked, count)
	}
	return nil
}
