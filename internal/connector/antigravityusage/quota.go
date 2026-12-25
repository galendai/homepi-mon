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

// observation is one reading of the Gemini subscription pool windows. The
// CLI's raw response, account identity and descriptions are never retained.
type observation struct {
	ObservedAt time.Time
	FiveHour   *quota
	Weekly     *quota
}

type quota struct {
	Percent *decimal.Decimal
	Reset   *time.Time
	Window  protocol.Window
}

// maxRemainingFraction accepts modest upstream overshoot or bonus quota (such
// as 1.00525 reported by agy 1.6.4) while still catching a schema change to
// 0..100 percentages. Values in (1, maxRemainingFraction] are clamped to 1.
var maxRemainingFraction = big.NewRat(2, 1)

var quotaBuckets = map[string]protocol.Window{
	"gemini-5h":     protocol.WindowRolling5h,
	"gemini-weekly": protocol.WindowWeekly,
}

// bucketHead is the only part common to every bucket. Credit and unknown
// buckets may carry other fields with other shapes, so subscription-specific
// fields are decoded only after the ID is known.
type bucketHead struct {
	ID string `json:"id"`
}

// bucketFlags is validated only for recognised subscription buckets.
type bucketFlags struct {
	Disabled bool `json:"disabled"`
}

// usageBucket is the bounded projection of one active subscription bucket.
type usageBucket struct {
	Remaining json.RawMessage `json:"remaining_fraction"`
	Reset     string          `json:"reset_time"`
}

// parseUsage validates the envelope and extracts the active Gemini 5-hour and
// weekly quota buckets without collapsing them into a single window.
func parseUsage(raw []byte, at time.Time) (observation, error) {
	var doc struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Buckets []json.RawMessage `json:"buckets"`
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
	obs := observation{ObservedAt: at}
	seen := make(map[string]bool, len(quotaBuckets))
	for _, group := range doc.Command.Data.Groups {
		for _, raw := range group.Buckets {
			var head bucketHead
			if json.Unmarshal(raw, &head) != nil {
				return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity usage bucket")
			}
			window, known := quotaBuckets[head.ID]
			if !known {
				continue
			}
			// A repeated subscription bucket means the CLI changed its
			// grouping, so the quota reading can no longer be trusted.
			if seen[head.ID] {
				return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "duplicate Antigravity quota bucket")
			}
			seen[head.ID] = true
			var flags bucketFlags
			if json.Unmarshal(raw, &flags) != nil {
				return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota bucket")
			}
			if flags.Disabled {
				continue
			}
			var b usageBucket
			if json.Unmarshal(raw, &b) != nil {
				return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota bucket")
			}
			var resetPtr *time.Time
			if b.Reset != "" {
				reset, err := time.Parse(time.RFC3339Nano, b.Reset)
				if err != nil || reset.IsZero() {
					return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota fraction or reset time")
				}
				utc := reset.UTC()
				resetPtr = &utc
			}
			fraction, ok := remainingFraction(b.Remaining)
			if !ok {
				return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota fraction or reset time")
			}
			// Round exact fractions only when writing HomePi's wire decimal.
			percent := new(big.Rat).Mul(fraction, big.NewRat(100, 1)).FloatString(decimal.MaxScale)
			value, err := decimal.Parse(strings.TrimRight(strings.TrimRight(percent, "0"), "."))
			if err != nil {
				return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota percentage")
			}
			q := &quota{Percent: &value, Reset: resetPtr, Window: window}
			switch window {
			case protocol.WindowRolling5h:
				obs.FiveHour = q
			case protocol.WindowWeekly:
				obs.Weekly = q
			}
		}
	}
	if obs.FiveHour == nil && obs.Weekly == nil {
		return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "no active Antigravity subscription quota")
	}
	return obs, nil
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
	if !ok || value.Sign() < 0 || value.Cmp(maxRemainingFraction) > 0 {
		return nil, false
	}
	one := big.NewRat(1, 1)
	if value.Cmp(one) > 0 {
		return one, true
	}
	return value, true
}
