// Package antigravityusage reads quota observations exported by the official
// Antigravity CLI status line on the node host.
package antigravityusage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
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
		MetricIDSuffixes: []string{"gemini", "claude"},
	})
}

type usageConnector struct {
	spec config.ProviderConfig
	mu   sync.Mutex
	file os.FileInfo
	last *protocol.MetricSnapshot
}

func (c *usageConnector) ID() string       { return c.spec.ID }
func (c *usageConnector) Provider() string { return "antigravity" }

func (c *usageConnector) ValidateConfig() error {
	if err := c.spec.ValidateAntigravityUsage(); err != nil {
		return connector.Errorf(protocol.ErrInvalidConfig, "%s", err)
	}
	return nil
}

func (c *usageConnector) Collect(ctx context.Context) ([]protocol.ProviderMetric, error) {
	if err := c.ValidateConfig(); err != nil {
		return nil, err
	}
	dir, err := cacheDir()
	if err != nil {
		return nil, err
	}
	return c.collect(ctx, dir, time.Now)
}

func (c *usageConnector) collect(ctx context.Context, dir string, clock func() time.Time) ([]protocol.ProviderMetric, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkDir(dir); err != nil {
		return nil, quotaFileError(err)
	}
	path := filepath.Join(dir, cacheName)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, quotaFileError(err)
	}
	interval, _ := c.spec.IntervalDuration()
	stale, _ := c.spec.StaleAfterDuration()
	if c.last != nil && !connector.IsForceRefresh(ctx) && os.SameFile(info, c.file) &&
		info.Mode() == c.file.Mode() && info.Size() == c.file.Size() && info.ModTime().Equal(c.file.ModTime()) {
		age := clock().Sub(c.last.GeneratedAt)
		// Reserve the next interval plus a 20% scheduling margin before expiry.
		if age >= 0 && age < 15*time.Minute && age+interval/5 < stale-interval {
			return c.last.Clone().Metrics, nil
		}
	}

	obs, info, err := readObservation(path)
	if err != nil {
		return nil, quotaFileError(err)
	}
	now := clock()
	if obs.ObservedAt.After(now) {
		return nil, connector.Errorf(protocol.ErrSchemaChanged, "Antigravity quota observation is in the future")
	}
	status := protocol.StatusOK
	if now.Sub(obs.ObservedAt) > stale {
		if connector.IsForceRefresh(ctx) {
			return nil, connector.Errorf(protocol.ErrNetwork, "Antigravity quota reading is stale; open /usage in the CLI on the node")
		}
		status = protocol.StatusStale
	}
	snapshot := &protocol.MetricSnapshot{GeneratedAt: obs.ObservedAt}
	for _, pool := range []struct {
		id, name string
		order    int
		reading  *quota
	}{{"gemini", "AGY Gemini", 24, obs.Gemini}, {"claude", "AGY Claude", 25, obs.Claude}} {
		q := pool.reading
		if q == nil {
			continue
		}
		limit := decimal.New(100, 0)
		snapshot.Metrics = append(snapshot.Metrics, protocol.ProviderMetric{
			ID: c.spec.ID + "." + pool.id, Provider: c.Provider(), AccountLabel: c.spec.AccountLabel,
			DisplayName: pool.name, Order: pool.order, Group: "coding",
			MetricKind: protocol.KindQuota, Value: q.Percent, Limit: &limit, Unit: "percent",
			Window: q.Window, ResetsAt: &q.Reset, ObservedAt: obs.ObservedAt, StaleAfter: protocol.Duration(stale),
			Precision: protocol.PrecisionVerified, SourceKind: protocol.SourceOfficialCLI,
			Status: status, Derived: []string{"percent"},
		})
	}
	c.file, c.last = info, snapshot
	return snapshot.Clone().Metrics, nil
}

func quotaFileError(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return connector.Errorf(protocol.ErrNetwork, "no Antigravity quota reading; enable the CLI status line on the node")
	}
	var classified *connector.Error
	if errors.As(err, &classified) {
		return classified
	}
	return connector.Errorf(protocol.ErrInvalidConfig, "cannot access the Antigravity quota file")
}
