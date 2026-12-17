package opensearch

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/icansemiz/laravel-go-opensearch/internal/client"
)

// Settings holds OpenSearch settings without the surrounding "settings" object.
// Both "key" and "index.key" are accepted. Use nil to reset a dynamic setting.
type Settings map[string]any

// ErrReindexRequired indicates that the change needs a new backing index.
var ErrReindexRequired = errors.New("opensearch: static setting requires reindexing")

func normalize(input Settings, patch bool) (Settings, error) {
	out := Settings{}
	if len(input) == 0 {
		return out, nil
	}
	// Copy nested analysis settings too. One request must not mutate another's defaults.
	data, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("opensearch: invalid settings: %w", err)
	}
	var cloned Settings
	if err := json.Unmarshal(data, &cloned); err != nil {
		return nil, err
	}
	for name, value := range cloned {
		key := strings.TrimPrefix(name, "index.")
		if key == "" || key == "index" || strings.HasPrefix(key, "index.") || strings.ContainsAny(key, "*?") {
			return nil, fmt.Errorf("opensearch: use an explicit setting name, got %q", name)
		}
		if _, exists := out[key]; exists {
			return nil, fmt.Errorf("opensearch: duplicate setting %q", key)
		}
		if !patch && value == nil {
			return nil, fmt.Errorf("opensearch: remove unset creation setting %q", key)
		}
		switch key {
		case "number_of_shards", "number_of_replicas":
			if value != nil {
				n, err := strconv.Atoi(fmt.Sprint(value))
				if err != nil || n < 0 || (key == "number_of_shards" && n == 0) {
					return nil, fmt.Errorf("opensearch: invalid %s", key)
				}
				value = n
			}
		}
		if patch {
			group, _, _ := strings.Cut(key, ".")
			switch group {
			case "number_of_shards", "number_of_routing_shards", "routing_partition_size", "analysis", "sort":
				return nil, fmt.Errorf("%w: %s", ErrReindexRequired, key)
			}
		}
		out[key] = value
	}
	return out, nil
}

// Normalized defaults contain only JSON objects, arrays and scalar values.
// Copy the mutable parts before exposing them to a resolver or caller.
func cloneSettings(input map[string]any) map[string]any {
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = cloneValue(value)
	}
	return out
}

func cloneValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return cloneSettings(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneValue(item)
		}
		return out
	default:
		return value
	}
}

// IndexSettings reads the explicit settings of one index or single-index alias.
// Pass the full logical name, including SEARCH_PREFIX.
func (e *Engine) IndexSettings(ctx context.Context, name string) (Settings, error) {
	resolved, err := e.resolve(ctx, name)
	if err != nil {
		return nil, err
	}
	body, err := resolved.api.Index(ctx, "GET", name, "/_settings?flat_settings=true", nil)
	if err != nil {
		return nil, err
	}
	var result map[string]struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("opensearch: invalid settings response: %w", err)
	}
	if len(result) == 1 {
		for _, entry := range result {
			return normalize(entry.Settings, false)
		}
	}
	return nil, fmt.Errorf("opensearch: %s must refer to exactly one index", name)
}

// UpdateIndexSettings patches one dedicated concrete index or managed generation.
// It rejects shared and external aliases before sending the patch.
// Persist desired settings in the application as well for future rebuilds.
func (e *Engine) UpdateIndexSettings(ctx context.Context, name string, changes Settings) error {
	patch, err := normalize(changes, true)
	if err != nil || len(patch) == 0 {
		return err
	}
	resolved, err := e.resolve(ctx, name)
	if err != nil {
		return err
	}
	physical, err := resolved.indices.Current(ctx, name)
	if err != nil {
		return err
	}
	return resolved.applyIndexSettings(ctx, physical, patch)
}

// The caller has resolved the target and validated the patch. During a rebuild
// the old generation may no longer own the alias when writes are restored.
func (e *Engine) applyIndexSettings(ctx context.Context, name string, patch Settings) error {
	if len(patch) == 0 {
		return nil
	}
	body, err := e.api.Index(ctx, "PUT", name, "/_settings", map[string]any{"index": patch})
	return client.Acknowledged(name, body, err)
}

// ClusterSettings separates the server's persistent, temporary and default values.
type ClusterSettings struct {
	Persistent Settings `json:"persistent,omitempty"`
	Transient  Settings `json:"transient,omitempty"`
	Defaults   Settings `json:"defaults,omitempty"`
}

// ClusterSettings reads cluster-wide settings using the configured connection.
func (e *Engine) ClusterSettings(ctx context.Context) (ClusterSettings, error) {
	var settings ClusterSettings
	resolved, err := e.resolve(ctx, "")
	if err != nil {
		return settings, err
	}
	body, err := resolved.api.Request(ctx, "GET", "/_cluster/settings?flat_settings=true&include_defaults=true", nil)
	if err != nil {
		return settings, err
	}
	err = json.Unmarshal(body, &settings)
	return settings, err
}

// UpdateClusterSettings explicitly patches cluster-wide dynamic settings.
// Only call this from trusted administration code with authorized settings.
func (e *Engine) UpdateClusterSettings(ctx context.Context, patch ClusterSettings) error {
	if len(patch.Defaults) != 0 || len(patch.Persistent)+len(patch.Transient) == 0 {
		return errors.New("opensearch: provide persistent or transient settings only")
	}
	for _, values := range []Settings{patch.Persistent, patch.Transient} {
		for key := range values {
			if key == "" || strings.ContainsAny(key, "*?") {
				return errors.New("opensearch: specify individual cluster settings")
			}
		}
	}
	resolved, err := e.resolve(ctx, "")
	if err != nil {
		return err
	}
	body, err := resolved.api.Request(ctx, "PUT", "/_cluster/settings", patch)
	return client.Acknowledged("cluster settings", body, err)
}

// Configuration is a JSON-ready view of application settings. It never includes
// the password or transport. Keep access to the settings view restricted.
type Configuration struct {
	Host        string   `json:"host"`
	Username    string   `json:"username"`
	HasPassword bool     `json:"has_password"`
	Timeout     string   `json:"timeout"`
	Refresh     string   `json:"refresh"`
	Settings    Settings `json:"settings"`
}

// Configuration reads the desired settings. IndexSettings reads the live index.
func (e *Engine) Configuration(ctx context.Context, index string) (Configuration, error) {
	resolved, err := e.resolve(ctx, index)
	if err != nil {
		return Configuration{}, err
	}
	cfg := resolved.cfg
	return Configuration{
		Host: cfg.Host, Username: cfg.Username, HasPassword: cfg.Password != "", Timeout: cfg.Timeout.String(),
		Refresh: cfg.Refresh, Settings: cloneSettings(cfg.Settings),
	}, nil
}
