package antigravityusage

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/galendai/homepi-mon/internal/config"
	"github.com/galendai/homepi-mon/internal/connector"
	"github.com/galendai/homepi-mon/internal/protocol"
	"github.com/galendai/homepi-mon/internal/providermeta"
)

var observed = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// usageJSON mirrors an `agy 1.5.22+` response with a weekly quota lower than
// the 5-hour quota, a disabled bucket that omits reset_time, AI-credit buckets
// whose fields have their own shapes, and an unknown bucket.
const usageJSON = `{"conversation_id":"discard-me","status":"SUCCESS","command":{"name":"usage","data":{"groups":[
	{"name":"Gemini Models","buckets":[
		{"id":"g1-credits","remaining_amount":500,"reset_time":123},
		{"id":"unknown-flags","remaining_amount":5,"disabled":1},
		{"id":"unknown-credits","remaining_amount":5,"reset_time":{"seconds":5}},
		{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.4451,"reset_time":"2026-01-05T08:50:00Z"},
		{"id":"gemini-5h","window":"5h","remaining_fraction":0.837,"reset_time":"2026-01-01T03:40:00Z"}]},
	{"name":"Claude and GPT models","buckets":[
		{"id":"3p-weekly","window":"weekly","remaining_fraction":0,"reset_time":"2026-01-04T00:00:00Z"},
		{"id":"3p-5h","window":"5h","disabled":true,"remaining_fraction":1}]}]}}}`

func testSpec() config.ProviderConfig {
	return config.ProviderConfig{ID: "agy-main", Type: typeID, AccountLabel: "main",
		Region: "global", Interval: "5m", StaleAfter: "20m"}
}

func fixedRun(raw string) func(context.Context) ([]byte, error) {
	return func(context.Context) ([]byte, error) { return []byte(raw), nil }
}

func TestUsageJSONToProviderMetrics(t *testing.T) {
	meta, ok := providermeta.Lookup(typeID)
	if !ok || !reflect.DeepEqual(meta.MetricIDSuffixes, []string{"gemini.5h", "gemini.weekly"}) {
		t.Fatalf("providermeta = %+v, %v", meta, ok)
	}
	c := usageConnector{spec: testSpec(), run: fixedRun(usageJSON), now: func() time.Time { return observed }}
	ms, err := c.Collect(context.Background())
	if err != nil || len(ms) != 2 {
		t.Fatalf("collect = %+v, %v", ms, err)
	}
	for i, want := range []struct {
		id, name, value string
		reset           time.Duration
		window          protocol.Window
	}{
		{"agy-main.gemini.5h", "AGY Gemini", "83.7", 3*time.Hour + 40*time.Minute, protocol.WindowRolling5h},
		{"agy-main.gemini.weekly", "AGY Gemini", "44.51", 4*24*time.Hour + 8*time.Hour + 50*time.Minute, protocol.WindowWeekly},
	} {
		m := ms[i]
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
		if m.ID != want.id || m.DisplayName != want.name || m.Value.String() != want.value || m.Window != want.window ||
			!m.ResetsAt.Equal(observed.Add(want.reset)) || !m.ObservedAt.Equal(observed) || m.Order != 24+i ||
			m.Provider != "antigravity" || m.AccountLabel != "main" || m.Group != "coding" || m.Unit != "percent" ||
			m.Limit.String() != "100" || m.Status != protocol.StatusOK || m.Precision != protocol.PrecisionVerified ||
			m.SourceKind != protocol.SourceOfficialCLI || strings.Join(m.Derived, ",") != "percent" ||
			m.StaleAfter != protocol.Duration(20*time.Minute) {
			t.Fatalf("window %d = %+v", i, m)
		}
	}
	if _, err := c.Collect(connector.WithForceRefresh(context.Background())); err != nil {
		t.Fatalf("forced refresh = %v", err)
	}
}

func TestUsageJSONSupportsSingleActiveWindow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		raw       string
		wantID    string
		wantOrder int
		wantValue string
		wantWin   protocol.Window
	}{
		{
			name: "weekly only when 5h is disabled",
			raw: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[
				{"id":"gemini-weekly","window":"weekly","remaining_fraction":0,"reset_time":"2026-01-04T00:00:00Z"},
				{"id":"gemini-5h","window":"5h","disabled":true,"remaining_fraction":1}]}]}}}`,
			wantID: "agy-main.gemini.weekly", wantOrder: 25, wantValue: "0", wantWin: protocol.WindowWeekly,
		},
		{
			name: "5h only when weekly is disabled",
			raw: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[
				{"id":"gemini-weekly","window":"weekly","disabled":true,"remaining_fraction":1},
				{"id":"gemini-5h","window":"5h","remaining_fraction":0.62,"reset_time":"2026-01-01T02:00:00Z"}]}]}}}`,
			wantID: "agy-main.gemini.5h", wantOrder: 24, wantValue: "62", wantWin: protocol.WindowRolling5h,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := usageConnector{spec: testSpec(), run: fixedRun(tc.raw), now: func() time.Time { return observed }}
			ms, err := c.Collect(context.Background())
			if err != nil || len(ms) != 1 {
				t.Fatalf("collect = %+v, %v", ms, err)
			}
			m := ms[0]
			if m.ID != tc.wantID || m.Order != tc.wantOrder || m.Value.String() != tc.wantValue || m.Window != tc.wantWin {
				t.Fatalf("metric = %+v", m)
			}
		})
	}
}

func TestUsageJSONRejectsInvalidEnvelopes(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"malformed", `{`},
		{"trailing data", usageJSON + "{}"},
		{"failed status", `{"status":"FAILURE","command":{"name":"usage","data":{"groups":[]}}}`},
		{"wrong command", `{"status":"SUCCESS","command":{"name":"models","data":{"groups":[]}}}`},
		{"no buckets", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`},
		{"unknown buckets only", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[
			{"id":"g1-credits","remaining_amount":500}]}]}}}`},
		{"disabled only", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[
			{"id":"gemini-5h","disabled":true,"remaining_fraction":1},
			{"id":"3p-weekly","disabled":true,"remaining_fraction":1}]}]}}}`},
		{"duplicate bucket", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[
			{"id":"gemini-5h","remaining_fraction":0.5,"reset_time":"2026-01-01T01:00:00Z"}]},
			{"buckets":[{"id":"gemini-5h","remaining_fraction":0.4,"reset_time":"2026-01-01T02:00:00Z"}]}]}}}`},
		{"null fraction", bucketJSON(`null`, `"2026-01-01T01:00:00Z"`)},
		{"missing fraction", bucketJSON(``, `"2026-01-01T01:00:00Z"`)},
		{"string fraction", bucketJSON(`"private-marker"`, `"2026-01-01T01:00:00Z"`)},
		{"negative fraction", bucketJSON(`-0.01`, `"2026-01-01T01:00:00Z"`)},
		{"fraction above ceiling", bucketJSON(`2.01`, `"2026-01-01T01:00:00Z"`)},
		{"percentage-scaled fraction", bucketJSON(`100`, `"2026-01-01T01:00:00Z"`)},
		{"huge exponent", bucketJSON(`1e-999999999`, `"2026-01-01T01:00:00Z"`)},
		{"malformed reset", bucketJSON(`0.5`, ``)},
		{"invalid reset", bucketJSON(`0.5`, `"bad"`)},
		{"zero reset", bucketJSON(`0.5`, `"0001-01-01T00:00:00Z"`)},
		{"numeric reset on subscription bucket", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[
			{"id":"gemini-5h","remaining_fraction":0.5,"reset_time":123}]}]}}}`},
		{"numeric disabled on subscription bucket", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[
			{"id":"gemini-5h","remaining_fraction":0.5,"disabled":1,"reset_time":"2026-01-01T01:00:00Z"}]}]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseUsage([]byte(tc.raw), observed)
			if connector.Classify(err) != protocol.ErrSchemaChanged {
				t.Fatalf("want schema_changed, got %v", err)
			}
			if strings.Contains(err.Error(), "private-marker") {
				t.Fatalf("schema error leaked CLI content: %v", err)
			}
		})
	}
}

func bucketJSON(fraction, reset string) string {
	return `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[
		{"id":"gemini-5h","remaining_fraction":` + fraction + `,"reset_time":` + reset + `}]}]}}}`
}

func TestUsageJSONKeepsExactFractionsAndNanosecondResets(t *testing.T) {
	raw := bucketJSON(`0.19808286428451538`, `"2026-01-01T05:00:00Z"`)
	obs, err := parseUsage([]byte(raw), observed)
	if err != nil || obs.FiveHour == nil || obs.Weekly != nil || obs.FiveHour.Percent.String() != "19.808286428" {
		t.Fatalf("exact fraction = %+v, %v", obs, err)
	}
	// A lower weekly remaining fraction must never hide or overwrite the 5-hour window.
	obs, err = parseUsage([]byte(usageJSON), observed)
	if err != nil || obs.FiveHour == nil || obs.Weekly == nil ||
		obs.FiveHour.Percent.String() != "83.7" || obs.Weekly.Percent.String() != "44.51" {
		t.Fatalf("independent windows = %+v, %v", obs, err)
	}
	// RFC3339Nano is the CLI's documented reset format.
	obs, err = parseUsage([]byte(bucketJSON(`0.5`, `"2026-01-01T01:00:00.123456789Z"`)), observed)
	if err != nil || obs.FiveHour == nil || obs.FiveHour.Reset == nil || obs.FiveHour.Reset.Nanosecond() != 123456789 {
		t.Fatalf("nanosecond reset = %+v, %v", obs, err)
	}
}

func TestUsageJSONClampsOvershootAndAllowsOmittedResetTime(t *testing.T) {
	// agy 1.6.4 can report remaining_fraction slightly above 1 (e.g. 1.00525)
	// and omit reset_time on full idle buckets.
	raw := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[
		{"id":"gemini-weekly","window":"weekly","remaining_fraction":1.0052525997161865,"reset_time":"2026-01-05T08:50:00Z"},
		{"id":"gemini-5h","window":"5h","remaining_fraction":1}]}]}}}`
	c := usageConnector{spec: testSpec(), run: fixedRun(raw), now: func() time.Time { return observed }}
	ms, err := c.Collect(context.Background())
	if err != nil || len(ms) != 2 {
		t.Fatalf("collect = %+v, %v", ms, err)
	}
	for _, m := range ms {
		if err := m.Validate(); err != nil {
			t.Fatalf("validate %s: %v", m.ID, err)
		}
		if m.Value.String() != "100" {
			t.Fatalf("%s value = %s, want 100", m.ID, m.Value)
		}
	}
	if ms[0].ID != "agy-main.gemini.5h" || ms[0].ResetsAt != nil {
		t.Fatalf("5h metric = %+v", ms[0])
	}
	if ms[1].ID != "agy-main.gemini.weekly" || ms[1].ResetsAt == nil || !ms[1].ResetsAt.Equal(time.Date(2026, 1, 5, 8, 50, 0, 0, time.UTC)) {
		t.Fatalf("weekly metric = %+v", ms[1])
	}

	// Boundary values at the ceiling clamp cleanly; empty reset_time is treated as omitted.
	obs, err := parseUsage([]byte(bucketJSON(`2`, `""`)), observed)
	if err != nil || obs.FiveHour == nil || obs.FiveHour.Percent.String() != "100" || obs.FiveHour.Reset != nil {
		t.Fatalf("ceiling fraction = %+v, %v", obs, err)
	}
}

func TestCollectPassesRunnerResultsAndValidatesConfig(t *testing.T) {
	auth := connector.Errorf(protocol.ErrAuth, "not signed in")
	c := usageConnector{spec: testSpec(), run: func(context.Context) ([]byte, error) { return nil, auth }}
	if _, err := c.Collect(context.Background()); !errors.Is(err, auth) {
		t.Fatalf("runner error = %v", err)
	}
	bad := testSpec()
	bad.Region = "cn"
	c = usageConnector{spec: bad, run: func(context.Context) ([]byte, error) {
		t.Fatal("runner ran with an invalid config")
		return nil, nil
	}}
	if _, err := c.Collect(context.Background()); connector.Classify(err) != protocol.ErrInvalidConfig {
		t.Fatalf("invalid config = %v", err)
	}
}
