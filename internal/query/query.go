// Package query translates Laravel searches to OpenSearch requests and results.
package query

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/search"
)

type object = map[string]any

func Build(index *search.Index, request search.Request, page *Cursor) (object, error) {
	if request.Mode != search.TextSearch {
		return nil, errors.New("opensearch: semantic and hybrid searches are unsupported, use text search")
	}
	query, err := buildQuery(index, request)
	if err != nil {
		return nil, err
	}
	params := object{
		"query": query, "sort": orders(index, request),
		"from": request.Offset, "size": request.Limit,
		"track_total_hits": request.Count, "_source": false,
	}
	maps.Copy(params, request.Options)
	if page != nil {
		if err := page.prepare(params, request); err != nil {
			return nil, err
		}
	}
	return params, nil
}

func buildQuery(index *search.Index, request search.Request) (object, error) {
	match := object{"match_all": object{}}
	if strings.TrimSpace(request.Terms) != "" {
		var fields []string
		for _, field := range index.Text() {
			name := field.Column
			if field.Weight > 1 {
				name += "^" + strconv.Itoa(field.Weight)
			}
			fields = append(fields, name)
		}
		match = object{"multi_match": object{
			"query": request.Terms, "fields": fields, "type": "bool_prefix", "operator": "and",
		}}
	}
	if len(request.Filters) == 0 {
		return match, nil
	}
	var filters []object
	for _, filter := range request.Filters {
		clause, err := condition(index, filter)
		if err != nil {
			return nil, err
		}
		filters = append(filters, clause)
	}
	return object{"bool": object{"must": match, "filter": filters}}, nil
}

func exact(index *search.Index, column string) string {
	if field, ok := index.Field(column); ok && field.Match != search.NoMatch {
		return column + ".keyword"
	}
	return column
}

func condition(index *search.Index, f search.Filter) (object, error) {
	field := exact(index, f.Column)
	exists := object{"exists": object{"field": field}}
	var clause object
	switch f.Op {
	case search.Equal, search.NotEqual:
		if f.Value == nil {
			if f.Op == search.NotEqual {
				return exists, nil
			}
			return object{"bool": object{"must_not": exists}}, nil
		}
		clause = object{"term": object{field: f.Value}}
	case search.In, search.NotIn:
		if len(f.Values) == 0 {
			if f.Op == search.NotIn {
				return object{"match_all": object{}}, nil
			}
			return object{"match_none": object{}}, nil
		}
		if slices.Contains(f.Values, nil) {
			return nil, fmt.Errorf("opensearch: nil in list filter on %s, use WhereEq or WhereNe for nulls", f.Column)
		}
		clause = object{"terms": object{field: f.Values}}
	case search.Less, search.LessOrEqual, search.Greater, search.GreaterOrEqual:
		if f.Value == nil {
			return nil, fmt.Errorf("opensearch: nil range bound on %s", f.Column)
		}
		op := map[search.Op]string{
			search.Less: "lt", search.LessOrEqual: "lte",
			search.Greater: "gt", search.GreaterOrEqual: "gte",
		}
		return object{"range": object{field: object{op[f.Op]: f.Value}}}, nil
	default:
		return nil, fmt.Errorf("opensearch: unknown filter operator %d", f.Op)
	}

	if f.Op == search.NotEqual || f.Op == search.NotIn {
		// SQL negative comparisons exclude nulls, while must_not alone includes them.
		return object{"bool": object{"filter": exists, "must_not": clause}}, nil
	}
	return clause, nil
}

func orders(index *search.Index, request search.Request) []object {
	var sort []object
	if len(request.Orders) == 0 && request.Terms != "" {
		sort = append(sort, object{"_score": "desc"})
	}
	byKey := false
	for _, order := range request.Orders {
		direction := "asc"
		if order.Desc {
			direction = "desc"
		}
		sort = append(sort, object{exact(index, order.Column): direction})
		if order.Column == index.Key.Column {
			byKey = true
		}
	}
	if !byKey {
		sort = append(sort, object{index.Key.Column: "desc"})
	}
	return sort
}

func ReadHits(body []byte, count bool) (search.Hits, error) {
	var raw object
	if err := json.Unmarshal(body, &raw); err != nil {
		return search.Hits{}, fmt.Errorf("opensearch: invalid search response: %w", err)
	}
	shards, _ := raw["_shards"].(object)
	failed, _ := shards["failed"].(float64)
	if raw["timed_out"] == true || failed > 0 {
		return search.Hits{}, errors.New("opensearch: search timed out or returned partial shard results")
	}

	hits, _ := raw["hits"].(object)
	rows, ok := hits["hits"].([]any)
	if !ok {
		return search.Hits{}, errors.New("opensearch: invalid search response, missing hits.hits")
	}
	total, _ := hits["total"].(object)
	n, ok := total["value"].(float64)
	if count && (!ok || total["relation"] != "eq" || n < 0 || n != float64(int(n)) || raw["terminated_early"] == true) {
		return search.Hits{}, errors.New("opensearch: pagination requires an exact hit count, enable track_total_hits and avoid early termination")
	}
	result := search.Hits{Raw: raw, Total: int(n), Keys: make([]string, len(rows))}
	for i, row := range rows {
		hit, _ := row.(object)
		key, ok := hit["_id"].(string)
		if !ok {
			return search.Hits{}, fmt.Errorf("opensearch: missing _id on hit %d", i)
		}
		result.Keys[i] = key
	}
	return result, nil
}
