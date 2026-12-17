package indices

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/icansemiz/laravel-go-opensearch/internal/client"
)

func Generation(name string) string {
	var id [8]byte
	rand.Read(id[:])
	return name + "-v-" + hex.EncodeToString(id[:])
}

// Current accepts a concrete index without aliases or one package-owned alias.
func (m Manager) Current(ctx context.Context, name string) (string, error) {
	body, err := m.API.Index(ctx, "GET", name, "/_alias", nil)
	if err != nil {
		return "", err
	}
	var reply map[string]struct {
		Aliases map[string]object `json:"aliases"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return "", err
	}
	if len(reply) == 1 {
		for physical, entry := range reply {
			if name == physical && entry.Aliases != nil && len(entry.Aliases) == 0 {
				return name, nil
			}
			id, ok := strings.CutPrefix(physical, name+"-v-")
			_, err := hex.DecodeString(id)
			alias := entry.Aliases[name]
			if ok && err == nil && len(id) == 16 && len(entry.Aliases) == 1 && len(alias) == 1 && alias["is_write_index"] == true {
				return physical, nil
			}
		}
	}
	return "", fmt.Errorf("opensearch: refusing to manage ambiguous or external alias %q", name)
}

func (m Manager) VerifyCount(ctx context.Context, name string, want int) error {
	body, err := m.API.Index(ctx, "GET", name, "/_count", nil)
	if err != nil {
		return err
	}
	var reply struct {
		Count  *int `json:"count"`
		Shards struct {
			Failed *int `json:"failed"`
		} `json:"_shards"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return err
	}
	if reply.Count == nil || *reply.Count != want || reply.Shards.Failed == nil || *reply.Shards.Failed != 0 {
		return fmt.Errorf("opensearch: unable to verify all %d imported rows in %s", want, name)
	}
	return nil
}

func (m Manager) Sequence(ctx context.Context, name string) (map[string]int64, error) {
	body, err := m.API.Index(ctx, "GET", name, "/_stats?level=shards&filter_path=indices.*.shards.*.routing.primary,indices.*.shards.*.seq_no.max_seq_no", nil)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Indices map[string]struct {
			Shards map[string][]struct {
				Routing struct {
					Primary bool `json:"primary"`
				} `json:"routing"`
				Seq struct {
					Max *int64 `json:"max_seq_no"`
				} `json:"seq_no"`
			} `json:"shards"`
		} `json:"indices"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, err
	}
	out := map[string]int64{}
	shards := reply.Indices[name].Shards
	for key, copies := range shards {
		for _, s := range copies {
			if s.Routing.Primary && s.Seq.Max != nil {
				out[key] = *s.Seq.Max
			}
		}
	}
	if len(out) == 0 || len(out) != len(shards) {
		return nil, fmt.Errorf("opensearch: missing primary shard sequence numbers for %s", name)
	}
	return out, nil
}

func (m Manager) BlockWrites(ctx context.Context, name string) error {
	block, err := m.API.Index(ctx, "PUT", name, "/_block/write", nil)
	if err := client.Acknowledged(name, block, err); err != nil {
		return err
	}
	var drained struct {
		Shards *bool `json:"shards_acknowledged"`
	}
	if err := json.Unmarshal(block, &drained); err != nil || (drained.Shards != nil && !*drained.Shards) {
		return fmt.Errorf("opensearch: could not drain writes on %s", name)
	}
	return nil
}

func (m Manager) Swap(ctx context.Context, alias, old, next string) error {
	body, err := m.API.Request(ctx, "POST", "/_aliases", object{"actions": []object{
		{"remove": object{"alias": alias, "index": old, "must_exist": true}},
		{"add": object{"alias": alias, "index": next, "is_write_index": true}},
	}})
	if err := client.Acknowledged(alias, body, err); err != nil {
		return fmt.Errorf("opensearch: check alias %s before removing either %s or %s: %w", alias, old, next, err)
	}
	return nil
}
