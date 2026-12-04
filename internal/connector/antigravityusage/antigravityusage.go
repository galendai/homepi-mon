// Package antigravityusage collects the official Antigravity CLI's Gemini
// subscription quota windows with the fixed read-only query `agy usage --json`.
package antigravityusage

import (
	"context"
	"time"

	"github.com/galendai/homepi-mon/internal/config"
	"github.com/galendai/homepi-mon/internal/connector"
	"github.com/galendai/homepi-mon/internal/decimal"
	"github.com/galendai/homepi-mon/internal/protocol"
	"github.com/galendai/homepi-mon/internal/providermeta"
	"github.com/galendai/homepi-mon/internal/secretstore"
)

const typeID = "antigravity_usage"

func init() {
	connector.Register(typeID, func(spec config.ProviderConfig, _ secretstore.Store) (connector.Connector, error) {
		return &usageConnector{spec: spec}, nil
	})
	providermeta.Register(providermeta.TypeMeta{
		TypeID: typeID, Label: "Antigravity Usage", Provider: "antigravity",
		MinInterval: config.AntigravityMinInterval, MinStaleAfter: config.AntigravityMinStaleAfter,
		SupportedRegions: []string{"global"}, DefaultRegion: "global",
		MetricIDSuffixes: []string{"gemini.5h", "gemini.weekly"},
	})
}

type usageConnector struct {
	spec config.ProviderConfig
	// run and now are injected by tests so Collect never needs a real process
	// or wall clock.
	run func(context.Context) ([]byte, error)
	now func() time.Time
}

func (c *usageConnector) ID() string       { return c.spec.ID }
func (c *usageConnector) Provider() string { return "antigravity" }

func (c *usageConnector) ValidateConfig() error {
	if err := c.spec.ValidateAntigravityUsage(); err != nil {
		return connector.Errorf(protocol.ErrInvalidConfig, "%s", err)
	}
	return nil
}

// Collect queries the CLI on every cycle and stamps the reading with the node
// clock, so a running desktop app or IDE is irrelevant to freshness.
func (c *usageConnector) Collect(ctx context.Context) ([]protocol.ProviderMetric, error) {
	if err := c.ValidateConfig(); err != nil {
		return nil, err
	}
	run := c.run
	if run == nil {
		run = runUsage
	}
	raw, err := run(ctx)
	if err != nil {
		return nil, err
	}
	now := c.now
	if now == nil {
		now = time.Now
	}
	obs, err := parseUsage(raw, now().UTC())
	if err != nil {
		return nil, err
	}
	stale, _ := c.spec.StaleAfterDuration()
	metrics := make([]protocol.ProviderMetric, 0, 2)
	for _, item := range []struct {
		suffix  string
		order   int
		reading *quota
	}{
		{"gemini.5h", 24, obs.FiveHour},
		{"gemini.weekly", 25, obs.Weekly},
	} {
		q := item.reading
		if q == nil {
			continue
		}
		limit := decimal.New(100, 0)
		metrics = append(metrics, protocol.ProviderMetric{
			ID: c.spec.ID + "." + item.suffix, Provider: c.Provider(), AccountLabel: c.spec.AccountLabel,
			DisplayName: "AGY Gemini", Order: item.order, Group: "coding",
			MetricKind: protocol.KindQuota, Value: q.Percent, Limit: &limit, Unit: "percent",
			Window: q.Window, ResetsAt: &q.Reset, ObservedAt: obs.ObservedAt, StaleAfter: protocol.Duration(stale),
			Precision: protocol.PrecisionVerified, SourceKind: protocol.SourceOfficialCLI,
			Status: protocol.StatusOK, Derived: []string{"percent"},
		})
	}
	return metrics, nil
}
