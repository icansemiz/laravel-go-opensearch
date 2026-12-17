// Package indices manages concrete OpenSearch indexes and their aliases.
package indices

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"go.laravel.com/search"

	"github.com/icansemiz/laravel-go-opensearch/internal/client"
)

type object = map[string]any

type Manager struct {
	API      *client.Client
	Settings map[string]any
}

func (m Manager) Create(ctx context.Context, index *search.Index, name string, alias bool) error {
	if len(index.Name) > 236 {
		return fmt.Errorf("opensearch: index name %q exceeds 236 bytes before the generation suffix", index.Name)
	}
	if !client.ValidName(index.Name) || index.Dimensions > 0 {
		return fmt.Errorf("opensearch: invalid name or unsupported embeddings for %q", index.Name)
	}
	payload := object{"mappings": mapping(index)}
	if len(m.Settings) > 0 {
		payload["settings"] = m.Settings
	}
	if alias {
		payload["aliases"] = object{index.Name: object{"is_write_index": true}}
	}
	body, err := m.API.Index(ctx, "PUT", name, "", payload)
	return client.Acknowledged(name, body, err)
}

func (m Manager) UpdateMapping(ctx context.Context, name string, index *search.Index) error {
	body, err := m.API.Index(ctx, "PUT", name, "/_mapping", mapping(index))
	return client.Acknowledged(name, body, err)
}

func mapping(index *search.Index) object {
	properties := object{index.Key.Column: property(index.Key)}
	for _, field := range index.Fields {
		properties[field.Column] = property(field)
	}
	return object{"dynamic": "strict", "properties": properties}
}

func property(field search.Field) object {
	switch field.Kind {
	case search.Int:
		return object{"type": "long"}
	case search.Float:
		return object{"type": "double"}
	case search.Bool:
		return object{"type": "boolean"}
	default:
		if field.Match == search.NoMatch {
			return object{"type": "keyword"}
		}
		text := object{"type": "text"}
		if field.Filter || field.Sort {
			text["fields"] = object{"keyword": object{"type": "keyword"}}
		}
		return text
	}
}

func (m Manager) RefreshIndex(ctx context.Context, name string) error {
	// Delete-by-query takes a snapshot that would miss unrefreshed writes.
	body, err := m.API.Index(ctx, "POST", name, "/_refresh", nil)
	if err != nil {
		return err
	}
	var refresh struct {
		Shards struct {
			Failed *int `json:"failed"`
		} `json:"_shards"`
	}
	if err := json.Unmarshal(body, &refresh); err != nil {
		return fmt.Errorf("opensearch: invalid refresh response: %w", err)
	}
	if refresh.Shards.Failed == nil {
		return fmt.Errorf("opensearch: missing shard status for refresh of %s", name)
	}
	if *refresh.Shards.Failed != 0 {
		return fmt.Errorf("opensearch: refresh of %s failed on %d shards", name, *refresh.Shards.Failed)
	}

	return nil
}

func (m Manager) DeleteAll(ctx context.Context, name string) error {
	body, err := m.API.Index(ctx, "POST", name, "/_delete_by_query?refresh=true", object{"query": object{"match_all": object{}}})
	if err == client.ErrMissing {
		return nil
	}
	if err != nil {
		return err
	}
	var result struct {
		TimedOut  bool  `json:"timed_out"`
		Failures  []any `json:"failures"`
		Deleted   *int  `json:"deleted"`
		Total     *int  `json:"total"`
		Conflicts int   `json:"version_conflicts"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("opensearch: invalid delete-by-query response: %w", err)
	}
	if result.Deleted == nil || result.TimedOut || len(result.Failures) != 0 || result.Conflicts != 0 {
		return fmt.Errorf("opensearch: incomplete flush of %s (timed out %t, %d failures, %d conflicts)", name, result.TimedOut, len(result.Failures), result.Conflicts)
	}
	if result.Total != nil && *result.Total != *result.Deleted {
		return fmt.Errorf("opensearch: incomplete flush of %s (deleted %d of %d)", name, *result.Deleted, *result.Total)
	}
	return nil
}

func (m Manager) Drop(ctx context.Context, name string) (bool, error) {
	body, err := m.API.Index(ctx, "DELETE", name, "", nil)
	if err == client.ErrMissing {
		return false, nil
	}
	err = client.Acknowledged(name, body, err)
	return err == nil, err
}
