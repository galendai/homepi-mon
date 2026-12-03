package antigravityusage

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/galendai/homepi-mon/internal/connector"
	"github.com/galendai/homepi-mon/internal/decimal"
	"github.com/galendai/homepi-mon/internal/protocol"
)

// observation is one reading of the two subscription pools. The CLI's raw
// response, account identity and descriptions are never retained.
type observation struct {
	ObservedAt time.Time
	Gemini     *quota
	Claude     *quota
}

type quota struct {
	Percent *decimal.Decimal
	Reset   time.Time
	Window  protocol.Window
}

const (
	poolGemini = 0
	poolClaude = 1
)

// quotaBuckets maps the four recognised bucket IDs to their pool and window.
// The CLI also reports AI-credit buckets, which stay outside HomePi's quota
// contract; unknown IDs are ignored rather than guessed.
var quotaBuckets = map[string]struct {
	pool   int
	window protocol.Window
}{
	"gemini-5h":     {poolGemini, protocol.WindowRolling5h},
	"gemini-weekly": {poolGemini, protocol.WindowWeekly},
	"3p-5h":         {poolClaude, protocol.WindowRolling5h},
	"3p-weekly":     {poolClaude, protocol.WindowWeekly},
}

// usageBucket is the bounded projection of one `agy usage --json` bucket.
// Disabled buckets may omit reset_time, so the fraction and reset stay raw
// until the bucket is known to be active.
type usageBucket struct {
	ID        string          `json:"id"`
	Disabled  bool            `json:"disabled"`
	Remaining json.RawMessage `json:"remaining_fraction"`
	Reset     string          `json:"reset_time"`
}

// parseUsage validates the envelope and reduces the buckets to the lowest
// remaining fraction per pool, preferring the earliest reset time on a tie.
func parseUsage(raw []byte, at time.Time) (observation, error) {
	var doc struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Buckets []usageBucket `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity usage JSON")
	}
	if doc.Status != "SUCCESS" || doc.Command.Name != "usage" {
		return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "unexpected Antigravity usage envelope")
	}
	var best [2]*quota
	var minimum [2]*big.Rat
	seen := make(map[string]bool, len(quotaBuckets))
	active := 0
	for _, group := range doc.Command.Data.Groups {
		for _, b := range group.Buckets {
			spec, known := quotaBuckets[b.ID]
			if !known {
				continue
			}
			// A repeated subscription bucket means the CLI changed its
			// grouping, so the two-pool contract can no longer be trusted.
			if seen[b.ID] {
				return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "duplicate Antigravity quota bucket")
			}
			seen[b.ID] = true
			if b.Disabled {
				continue
			}
			reset, err := time.Parse(time.RFC3339Nano, b.Reset)
			fraction, ok := remainingFraction(b.Remaining)
			if err != nil || reset.IsZero() || !ok {
				return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota fraction or reset time")
			}
			active++
			if best[spec.pool] != nil {
				cmp := fraction.Cmp(minimum[spec.pool])
				if cmp > 0 || (cmp == 0 && !reset.Before(best[spec.pool].Reset)) {
					continue
				}
			}
			// Compare exact fractions and round only when writing HomePi's wire decimal.
			percent := new(big.Rat).Mul(fraction, big.NewRat(100, 1)).FloatString(decimal.MaxScale)
			value, err := decimal.Parse(strings.TrimRight(strings.TrimRight(percent, "0"), "."))
			if err != nil {
				return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota percentage")
			}
			best[spec.pool] = &quota{Percent: &value, Reset: reset.UTC(), Window: spec.window}
			minimum[spec.pool] = fraction
		}
	}
	if active == 0 {
		return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "no active Antigravity subscription quota")
	}
	return observation{ObservedAt: at, Gemini: best[poolGemini], Claude: best[poolClaude]}, nil
}

func remainingFraction(raw json.RawMessage) (*big.Rat, bool) {
	var n json.Number
	if len(raw) > 128 || json.Unmarshal(raw, &n) != nil || n == "" {
		return nil, false
	}
	// Bound the exponent before allocating an exact rational for a CLI number.
	if i := strings.IndexAny(n.String(), "eE"); i >= 0 {
		exp, err := strconv.Atoi(n.String()[i+1:])
		if err != nil || exp < -400 || exp > 400 {
			return nil, false
		}
	}
	value, ok := new(big.Rat).SetString(n.String())
	if !ok || value.Sign() < 0 || value.Cmp(big.NewRat(1, 1)) > 0 {
		return nil, false
	}
	return value, true
}
