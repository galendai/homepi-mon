package antigravityusage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/galendai/homepi-mon/internal/config"
	"github.com/galendai/homepi-mon/internal/connector"
	"github.com/galendai/homepi-mon/internal/protocol"
)

var observed = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// usageJSON mirrors an `agy 1.5.22+` response with a disabled bucket that
// omits reset_time, AI-credit buckets whose fields have their own shapes, and
// an unknown bucket.
const usageJSON = `{"conversation_id":"discard-me","status":"SUCCESS","command":{"name":"usage","data":{"groups":[
	{"name":"Gemini Models","buckets":[
		{"id":"g1-credits","remaining_amount":500,"reset_time":123},
		{"id":"unknown-flags","remaining_amount":5,"disabled":1},
		{"id":"unknown-credits","remaining_amount":5,"reset_time":{"seconds":5}},
		{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.2555,"reset_time":"2026-01-01T02:00:00Z"},
		{"id":"gemini-5h","window":"5h","remaining_fraction":0.2555,"reset_time":"2026-01-01T01:00:00Z"}]},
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
		{"agy-main.gemini", "AGY Gemini", "25.55", time.Hour, protocol.WindowRolling5h},
		{"agy-main.claude", "AGY Claude", "0", 72 * time.Hour, protocol.WindowWeekly},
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
			t.Fatalf("pool %d = %+v", i, m)
		}
	}
	if _, err := c.Collect(connector.WithForceRefresh(context.Background())); err != nil {
		t.Fatalf("forced refresh = %v", err)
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
		{"fraction above one", bucketJSON(`1.01`, `"2026-01-01T01:00:00Z"`)},
		{"huge exponent", bucketJSON(`1e-999999999`, `"2026-01-01T01:00:00Z"`)},
		{"missing reset", bucketJSON(`0.5`, ``)},
		{"invalid reset", bucketJSON(`0.5`, `"bad"`)},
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

func TestUsageJSONKeepsExactFractionsAndTieBreak(t *testing.T) {
	raw := bucketJSON(`0.19808286428451538`, `"2026-01-01T05:00:00Z"`)
	obs, err := parseUsage([]byte(raw), observed)
	if err != nil || obs.Gemini == nil || obs.Gemini.Percent.String() != "19.808286428" {
		t.Fatalf("exact fraction = %+v, %v", obs.Gemini, err)
	}
	// The earliest reset wins a fraction tie, and the later one never replaces it.
	obs, err = parseUsage([]byte(usageJSON), observed)
	if err != nil || obs.Gemini == nil || !obs.Gemini.Reset.Equal(observed.Add(time.Hour)) {
		t.Fatalf("tie break = %+v, %v", obs.Gemini, err)
	}
	// RFC3339Nano is the CLI's documented reset format.
	obs, err = parseUsage([]byte(bucketJSON(`0.5`, `"2026-01-01T01:00:00.123456789Z"`)), observed)
	if err != nil || obs.Gemini == nil || obs.Gemini.Reset.Nanosecond() != 123456789 {
		t.Fatalf("nanosecond reset = %+v, %v", obs.Gemini, err)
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
