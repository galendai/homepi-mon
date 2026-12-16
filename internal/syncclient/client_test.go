package syncclient

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/galendai/homepi-mon/internal/protocol"
	"github.com/galendai/homepi-mon/internal/snapstore"
)

// U-S001 (Test-Module-002 U019): a session that received a valid liveness
// message resets the historical reconnect count before recording its outage.
func TestNextFailureCountResetsAfterHealthySession(t *testing.T) {
	if got := nextFailureCount(5, true); got != 1 {
		t.Fatalf("healthy session failure count = %d, want 1", got)
	}
	if got := nextFailureCount(5, false); got != 6 {
		t.Fatalf("unhealthy session failure count = %d, want 6", got)
	}
}

// U031 (Test-Module-002): redacting a dial error must not rescan the
// replacement marker and trap the reconnect goroutine in a busy loop.
func TestRedactURLTerminatesAndRedactsEveryURL(t *testing.T) {
	err := errors.New(`Get "https://192.168.10.107:8443/stream": proxyconnect tcp: dial "http://proxy.local:8080": refused`)
	done := make(chan string, 1)
	go func() {
		done <- redactURL(err)
	}()

	select {
	case got := <-done:
		want := `Get "https://[redacted]": proxyconnect tcp: dial "http://[redacted]": refused`
		if got != want {
			t.Fatalf("redactURL() = %q, want %q", got, want)
		}
		if strings.Contains(got, "192.168.10.107") || strings.Contains(got, "proxy.local") {
			t.Fatalf("redactURL() leaked a URL authority: %q", got)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("redactURL did not return; replacement text was likely rescanned")
	}
}

func TestApplySnapshotPersistsThrottledAndFlushes(t *testing.T) {
	dir := t.TempDir()
	binding := protocol.SourceBinding{NodeID: "dev-mac"}
	store, err := snapstore.New(dir, binding)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	seed := protocol.MetricSnapshot{
		SchemaVersion:   protocol.SchemaVersion,
		SourceEpoch:     "11111111-1111-1111-1111-111111111111",
		SnapshotVersion: 10,
		GeneratedAt:     now.Add(-time.Minute),
		SourceNode:      "dev-mac",
	}
	if err := store.Save(&seed); err != nil {
		t.Fatal(err)
	}

	client, err := New(Options{
		BaseURL:            "https://example.invalid",
		DeviceID:           "pi-kiosk",
		Token:              "tok",
		Binding:            binding,
		Store:              store,
		Now:                func() time.Time { return now },
		MinPersistInterval: 5 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}

	encode := func(epoch string, version uint64, at time.Time) []byte {
		raw, err := json.Marshal(protocol.MetricSnapshot{
			SchemaVersion:   protocol.SchemaVersion,
			SourceEpoch:     epoch,
			SnapshotVersion: version,
			GeneratedAt:     at,
			SourceNode:      "dev-mac",
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	loadVersion := func() (string, uint64) {
		s, err := store.Load()
		if err != nil {
			t.Fatal(err)
		}
		return s.SourceEpoch, s.SnapshotVersion
	}

	// First newer snapshot after startup persists immediately (Web Admin Display Apply probe).
	if !client.applySnapshot(encode(seed.SourceEpoch, 11, now)) {
		t.Fatal("v11 rejected")
	}
	if _, v := loadVersion(); v != 11 {
		t.Fatalf("persisted version after first startup snapshot = %d, want 11", v)
	}

	// Rapid same-epoch updates within 5m stay in memory without hitting disk.
	now = now.Add(time.Minute)
	if !client.applySnapshot(encode(seed.SourceEpoch, 12, now)) {
		t.Fatal("v12 rejected")
	}
	if got := client.Snapshot().SnapshotVersion; got != 12 {
		t.Fatalf("in-memory version = %d, want 12", got)
	}
	if _, v := loadVersion(); v != 11 {
		t.Fatalf("throttled snapshot wrote to disk early: got %d, want 11", v)
	}

	// FlushSnapshot writes pending dirty snapshot cleanly before shutdown.
	if err := client.FlushSnapshot(); err != nil {
		t.Fatalf("FlushSnapshot failed: %v", err)
	}
	if _, v := loadVersion(); v != 12 {
		t.Fatalf("persisted version after flush = %d, want 12", v)
	}

	// Epoch change persists immediately regardless of throttle interval.
	now = now.Add(10 * time.Second)
	newEpoch := "22222222-2222-2222-2222-222222222222"
	if !client.applySnapshot(encode(newEpoch, 1, now)) {
		t.Fatal("new epoch v1 rejected")
	}
	if ep, v := loadVersion(); ep != newEpoch || v != 1 {
		t.Fatalf("persisted after epoch change = (%s, %d), want (%s, 1)", ep, v, newEpoch)
	}

	// After MinPersistInterval elapses, same-epoch update persists to disk.
	now = now.Add(5 * time.Minute)
	if !client.applySnapshot(encode(newEpoch, 2, now)) {
		t.Fatal("new epoch v2 rejected")
	}
	if ep, v := loadVersion(); ep != newEpoch || v != 2 {
		t.Fatalf("persisted after interval = (%s, %d), want (%s, 2)", ep, v, newEpoch)
	}
}
