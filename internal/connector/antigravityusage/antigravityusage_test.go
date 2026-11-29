package antigravityusage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/galendai/homepi-mon/internal/config"
	"github.com/galendai/homepi-mon/internal/connector"
	"github.com/galendai/homepi-mon/internal/decimal"
	"github.com/galendai/homepi-mon/internal/protocol"
)

func testSpec() config.ProviderConfig {
	return config.ProviderConfig{ID: "agy-main", Type: typeID, AccountLabel: "main",
		Region: "global", Interval: "5m", StaleAfter: "20m"}
}

func testDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the status line connector supports macOS and Linux")
	}
	return filepath.Join(t.TempDir(), "antigravity")
}

var observed = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func event(fraction string) string {
	return fmt.Sprintf(`{"quota":{"gemini-5h":{"remaining_fraction":%s,"reset_time":"2026-01-01T05:00:00Z"}}}`, fraction)
}

func TestStatusLineToProviderMetrics(t *testing.T) {
	dir := testDir(t)
	raw := `{"email":"discard-me","transcript_path":"discard-me","model":{"id":"discard-me"},"quota":{
		"g1-credits":{"remaining_amount":500},
		"gemini-5h":{"remaining_fraction":0.2555,"reset_time":"2026-01-01T05:00:00Z"},
		"gemini-weekly":{"remaining_fraction":0.2555,"reset_time":"2026-01-01T02:00:00Z"},
		"3p-5h":{"remaining_fraction":0,"reset_time":"2026-01-01T04:00:00Z"},
		"3p-weekly":{"remaining_fraction":0.7,"reset_time":"2026-01-04T00:00:00Z"}}}`
	if err := record(dir, strings.NewReader(raw), observed); err != nil {
		t.Fatal(err)
	}
	wire, err := os.ReadFile(filepath.Join(dir, cacheName))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"discard-me", "email", "transcript_path", "model", "credits", "remaining_fraction"} {
		if bytes.Contains(wire, []byte(field)) {
			t.Fatalf("cache contains an input-only field: %s", field)
		}
	}
	c := usageConnector{spec: testSpec()}
	ms, err := c.collect(context.Background(), dir, func() time.Time { return observed })
	if err != nil || len(ms) != 2 {
		t.Fatalf("collect = %+v, %v", ms, err)
	}
	for i, want := range []struct {
		id, name, value string
		reset           time.Duration
		window          protocol.Window
	}{
		{"agy-main.gemini", "AGY Gemini", "25.55", 2 * time.Hour, protocol.WindowWeekly},
		{"agy-main.claude", "AGY Claude", "0", 4 * time.Hour, protocol.WindowRolling5h},
	} {
		m := ms[i]
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
		if m.ID != want.id || m.DisplayName != want.name || m.Value.String() != want.value || m.Window != want.window ||
			!m.ResetsAt.Equal(observed.Add(want.reset)) || !m.ObservedAt.Equal(observed) || m.Order != 24+i ||
			m.Provider != "antigravity" || m.AccountLabel != "main" || m.Group != "coding" || m.Unit != "percent" ||
			m.Limit.String() != "100" || m.Status != protocol.StatusOK || m.Precision != protocol.PrecisionVerified ||
			m.SourceKind != protocol.SourceOfficialCLI || strings.Join(m.Derived, ",") != "percent" {
			t.Fatalf("pool %d = %+v", i, m)
		}
	}
}

func TestPublisherValidatesOnlyQuotaData(t *testing.T) {
	dir := testDir(t)
	if err := record(dir, strings.NewReader(event("1.5e-2")), observed); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{}`, `{"quota":{"g1-credits":{"remaining_amount":10}}}`,
		`{"quota":{"3p-weekly":{"disabled":true}}}`} {
		if err := record(dir, strings.NewReader(raw), observed.Add(time.Hour)); err != nil {
			t.Fatalf("empty update: %v", err)
		}
	}
	for _, raw := range []string{
		event("null"), event(`"private-marker"`), event("-0.01"), event("1.01"), event("1e-999999999"),
		`{"quota":{"gemini-5h":{"reset_time":"2026-01-01T01:00:00Z"}}}`,
		`{"quota":{"3p-weekly":{"remaining_fraction":0.55,"reset_time":"bad"}}}`,
		event("1") + "{}", strings.Repeat(" ", 1<<20+1),
	} {
		err := record(dir, strings.NewReader(raw), observed.Add(time.Hour))
		if connector.Classify(err) != protocol.ErrSchemaChanged || strings.Contains(err.Error(), "private-marker") {
			t.Fatalf("want a redacted schema error, got %v", err)
		}
	}
	got, info, err := readObservation(filepath.Join(dir, cacheName))
	if err != nil || !got.ObservedAt.Equal(observed) || got.Claude != nil || got.Gemini.Percent.String() != "1.5" ||
		info.Mode().Perm() != 0o600 {
		t.Fatalf("retained reading = %+v, %v", got, err)
	}
}

func TestUnchangedCallbacksAndLastObservationTime(t *testing.T) {
	dir := testDir(t)
	path := filepath.Join(dir, cacheName)
	c := usageConnector{spec: testSpec()}
	now := observed
	clock := func() time.Time { return now }
	read := func(wantAt time.Time, wantValue string, wantStatus protocol.MetricStatus) {
		t.Helper()
		ms, err := c.collect(context.Background(), dir, clock)
		if err != nil || len(ms) != 1 || !ms[0].ObservedAt.Equal(wantAt) || ms[0].Status != wantStatus ||
			ms[0].Value.String() != wantValue || ms[0].Derived[0] != "percent" || ms[0].ResetsAt.IsZero() {
			t.Fatalf("reading = %+v, %v", ms, err)
		}
		if wantStatus == protocol.StatusStale && protocol.DeriveDisplayStatus(ms[0], protocol.Thresholds{}, now) != protocol.DisplayStale {
			t.Fatal("expired status line reading appeared live")
		}
		*ms[0].Value, *ms[0].ResetsAt, ms[0].Derived[0] = decimal.Decimal{}, time.Time{}, "edited"
	}
	post := func(s string, at time.Time) {
		t.Helper()
		if err := record(dir, strings.NewReader(event(s)), at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.collect(context.Background(), dir, clock); connector.Classify(err) != protocol.ErrNetwork {
		t.Fatalf("missing callback = %v", err)
	}
	post("1", now)
	read(observed, "100", protocol.StatusOK)
	now = observed.Add(4 * time.Minute)
	post("1", now)
	read(observed, "100", protocol.StatusOK)
	now = observed.Add(5 * time.Minute)
	post("1", now)
	read(now, "100", protocol.StatusOK)
	now = now.Add(time.Second)
	post("0.5", now)
	read(now, "50", protocol.StatusOK)
	last := now
	post("0.25", observed)
	read(last, "50", protocol.StatusOK)
	now = last.Add(21 * time.Minute)
	read(last, "50", protocol.StatusStale)
	if _, err := c.collect(connector.WithForceRefresh(context.Background()), dir, clock); connector.Classify(err) != protocol.ErrNetwork {
		t.Fatalf("explicit test reported a stale observation as fresh: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := c.collect(context.Background(), dir, clock); connector.Classify(err) != protocol.ErrNetwork {
		t.Fatalf("removed source = %v", err)
	}
}

func TestIdleReadLimitsAndForceRefresh(t *testing.T) {
	for _, tc := range []struct {
		name, stale string
		age         time.Duration
		force       bool
		want        string
	}{
		{"idle", "1h", 14 * time.Minute, false, "83"},
		{"manual", "1h", 5 * time.Minute, true, "61"},
		{"15 minutes", "1h", 15 * time.Minute, false, "61"},
		{"freshness margin", "15m", 9 * time.Minute, false, "61"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := testDir(t)
			now := observed
			clock := func() time.Time { return now }
			c := usageConnector{spec: testSpec()}
			c.spec.StaleAfter = tc.stale
			if err := record(dir, strings.NewReader(event("0.83")), now); err != nil {
				t.Fatal(err)
			}
			if _, err := c.collect(context.Background(), dir, clock); err != nil {
				t.Fatal(err)
			}
			// Keep the file identity, length and modification time to distinguish
			// a forced read from reuse of the cached generation.
			path := filepath.Join(dir, cacheName)
			wire, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			mtime := c.file.ModTime()
			wire = bytes.Replace(wire, []byte(`"83"`), []byte(`"61"`), 1)
			if err := os.WriteFile(path, wire, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, mtime, mtime); err != nil {
				t.Fatal(err)
			}
			now = now.Add(tc.age)
			ctx := context.Background()
			if tc.force {
				ctx = connector.WithForceRefresh(ctx)
			}
			ms, err := c.collect(ctx, dir, clock)
			if err != nil || len(ms) != 1 || ms[0].Value.String() != tc.want || !ms[0].ObservedAt.Equal(observed) {
				t.Fatalf("reading = %+v, %v", ms, err)
			}
		})
	}
}

func TestConcurrentPublishersKeepNewestCompleteObservation(t *testing.T) {
	dir := testDir(t)
	const n = 12
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := record(dir, strings.NewReader(event(fmt.Sprintf("0.%02d", i))), observed.Add(time.Duration(i)*time.Second)); err != nil {
				t.Errorf("publish: %v", err)
			}
		}()
	}
	wg.Wait()
	got, _, err := readObservation(filepath.Join(dir, cacheName))
	if err != nil || !got.ObservedAt.Equal(observed.Add((n-1)*time.Second)) || got.Gemini.Percent.String() != "11" {
		t.Fatalf("newest reading = %+v, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != cacheName {
		t.Fatalf("cache directory = %v, %v", entries, err)
	}
}

func TestPublisherRecoversCorruptionAndRejectsSymlink(t *testing.T) {
	dir := testDir(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, cacheName)
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := record(dir, strings.NewReader(event("0")), observed); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readObservation(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "missing")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := record(dir, strings.NewReader(event("0")), observed); connector.Classify(err) != protocol.ErrInvalidConfig {
		t.Fatalf("accepted a symlink: %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink target changed: %v", err)
	}
}
