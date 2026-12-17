// Package client handles OpenSearch HTTP requests and shared response errors.
package client

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"go.laravel.com/httpclient"
)

type Client struct {
	HTTP *httpclient.Client
}

// Reject wildcard and multi-name expressions. Index management also resolves aliases.
var indexName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,254}$`)

func ValidName(name string) bool { return indexName.MatchString(name) }

var (
	ErrBlocked = errors.New("opensearch: writes are blocked")
	ErrMissing = errors.New("opensearch: index does not exist")
	ErrExists  = errors.New("opensearch: index already exists")
)

type Failure struct {
	Type   string `json:"type"`
	Reason string `json:"reason"`
}

func (c *Client) Index(ctx context.Context, method, name, suffix string, body any) ([]byte, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("opensearch: invalid index name %q, check SEARCH_PREFIX and SearchIndex", name)
	}
	return c.Request(ctx, method, "/"+name+suffix, body)
}

func (c *Client) Request(ctx context.Context, method, path string, body any) ([]byte, error) {
	client := c.HTTP
	switch data := body.(type) {
	case nil:
	case []byte:
		client = client.Body(data, "application/x-ndjson")
	default:
		client = client.JSON(data)
	}
	res, err := client.Send(ctx, method, path)
	if err != nil {
		return nil, fmt.Errorf("opensearch: %s %s: %w", method, path, err)
	}
	if res.Successful() {
		return res.Body, nil
	}

	var reply struct {
		Error Failure `json:"error"`
	}
	_ = json.Unmarshal(res.Body, &reply)
	if res.Status == 404 && (method == http.MethodHead || reply.Error.Type == "index_not_found_exception") {
		return nil, ErrMissing
	}
	if res.Status == 400 && reply.Error.Type == "resource_already_exists_exception" {
		return nil, ErrExists
	}
	if reply.Error.Type == "cluster_block_exception" && strings.Contains(path, "/_bulk?") {
		return nil, fmt.Errorf("%w: %s: %.300s", ErrBlocked, path, reply.Error.Reason)
	}
	return nil, fmt.Errorf("opensearch: %s %s: HTTP %d %s %.300s", method, path, res.Status, reply.Error.Type, reply.Error.Reason)
}

func Acknowledged(name string, body []byte, err error) error {
	if err != nil {
		return err
	}
	var result struct {
		Acknowledged bool `json:"acknowledged"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("opensearch: invalid index response for %s: %w", name, err)
	}
	if !result.Acknowledged {
		return fmt.Errorf("opensearch: index change for %s was not acknowledged", name)
	}
	return nil
}
