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

// These are the only fields HomePi persists from a status line event.
type observation struct {
	ObservedAt time.Time `json:"observed_at"`
	Gemini     *quota    `json:"gemini,omitempty"`
	Claude     *quota    `json:"claude,omitempty"`
}

type quota struct {
	Percent *decimal.Decimal `json:"percent"`
	Reset   time.Time        `json:"resets_at"`
	Window  protocol.Window  `json:"window"`
}

func (q *quota) valid() bool {
	return q == nil || (q.Percent != nil && q.Percent.Cmp(decimal.Decimal{}) >= 0 &&
		q.Percent.Cmp(decimal.New(100, 0)) <= 0 && !q.Reset.IsZero() &&
		(q.Window == protocol.WindowRolling5h || q.Window == protocol.WindowWeekly))
}

func (q *quota) equal(other *quota) bool {
	if q == nil || other == nil {
		return q == other
	}
	return q.Percent.Cmp(*other.Percent) == 0 && q.Reset.Equal(other.Reset) && q.Window == other.Window
}

func parseStatusLine(raw []byte, at time.Time) (observation, error) {
	var event struct {
		Quota map[string]json.RawMessage `json:"quota"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		return observation{}, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity status line JSON")
	}
	gemini, err := selectPool(event.Quota, "gemini")
	if err != nil {
		return observation{}, err
	}
	claude, err := selectPool(event.Quota, "3p")
	if err != nil {
		return observation{}, err
	}
	return observation{ObservedAt: at.UTC(), Gemini: gemini, Claude: claude}, nil
}

func selectPool(buckets map[string]json.RawMessage, prefix string) (*quota, error) {
	var best *quota
	var minimum *big.Rat
	for _, period := range []struct {
		suffix string
		window protocol.Window
	}{{"-5h", protocol.WindowRolling5h}, {"-weekly", protocol.WindowWeekly}} {
		raw, ok := buckets[prefix+period.suffix]
		if !ok {
			continue
		}
		var b struct {
			Disabled bool            `json:"disabled"`
			Fraction json.RawMessage `json:"remaining_fraction"`
			Reset    string          `json:"reset_time"`
		}
		if json.Unmarshal(raw, &b) != nil {
			return nil, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota bucket")
		}
		if b.Disabled {
			continue
		}
		reset, err := time.Parse(time.RFC3339Nano, b.Reset)
		fraction, ok := remainingFraction(b.Fraction)
		if err != nil || reset.IsZero() || !ok {
			return nil, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota fraction or reset time")
		}
		if best != nil {
			cmp := fraction.Cmp(minimum)
			if cmp > 0 || (cmp == 0 && !reset.Before(best.Reset)) {
				continue
			}
		}
		// Compare exact fractions and round only when writing HomePi's wire decimal.
		percent := new(big.Rat).Mul(fraction, big.NewRat(100, 1)).FloatString(decimal.MaxScale)
		value, err := decimal.Parse(strings.TrimRight(strings.TrimRight(percent, "0"), "."))
		if err != nil {
			return nil, connector.Errorf(protocol.ErrSchemaChanged, "invalid Antigravity quota percentage")
		}
		best = &quota{Percent: &value, Reset: reset.UTC(), Window: period.window}
		minimum = fraction
	}
	return best, nil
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
