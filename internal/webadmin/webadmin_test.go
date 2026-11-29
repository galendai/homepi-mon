package webadmin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/galendai/homepi-mon/internal/config"
	"github.com/galendai/homepi-mon/internal/configtx"
	"github.com/galendai/homepi-mon/internal/displaydeploy"
	"github.com/galendai/homepi-mon/internal/protocol"
	"github.com/galendai/homepi-mon/internal/ui"
	"github.com/galendai/homepi-mon/internal/webadmin"

	// Pull every connector so init() registers the factory + meta
	// that the Service relies on.
	_ "github.com/galendai/homepi-mon/internal/connector/antigravityusage"
	_ "github.com/galendai/homepi-mon/internal/connector/codexusage"
	_ "github.com/galendai/homepi-mon/internal/connector/deepseek"
	_ "github.com/galendai/homepi-mon/internal/connector/grokusage"
	_ "github.com/galendai/homepi-mon/internal/connector/kimiapi"
	_ "github.com/galendai/homepi-mon/internal/connector/kimicoding"
	_ "github.com/galendai/homepi-mon/internal/connector/minimax"
	_ "github.com/galendai/homepi-mon/internal/connector/mock"
	_ "github.com/galendai/homepi-mon/internal/connector/opencodego"
)

type offlineDisplayManager struct{}

func (offlineDisplayManager) State(context.Context) (displaydeploy.State, error) {
	return displaydeploy.State{Remote: displaydeploy.RemoteStatus{Connected: false}}, nil
}
func (offlineDisplayManager) Edit(context.Context, displaydeploy.Edit) (displaydeploy.State, error) {
	return displaydeploy.State{}, errors.New("not used")
}
func (offlineDisplayManager) Test(context.Context) (displaydeploy.Result, error) {
	return displaydeploy.Result{}, errors.New("not used")
}
func (offlineDisplayManager) Apply(context.Context) (displaydeploy.Result, error) {
	return displaydeploy.Result{}, errors.New("not used")
}

type controlDisplayManager struct{}

type testedDisplayManager struct{ offlineDisplayManager }

func (testedDisplayManager) CandidateRevision() (string, error) { return "current", nil }
func (testedDisplayManager) Test(context.Context) (displaydeploy.Result, error) {
	return displaydeploy.Result{Revision: "current", Status: "tested"}, nil
}

func (controlDisplayManager) State(context.Context) (displaydeploy.State, error) {
	return displaydeploy.State{Configured: true, Profile: displaydeploy.Edit{DeviceID: "pi-kiosk"}}, nil
}
func (controlDisplayManager) Edit(context.Context, displaydeploy.Edit) (displaydeploy.State, error) {
	return displaydeploy.State{}, errors.New("not used")
}
func (controlDisplayManager) Test(context.Context) (displaydeploy.Result, error) {
	return displaydeploy.Result{}, errors.New("not used")
}
func (controlDisplayManager) Apply(context.Context) (displaydeploy.Result, error) {
	return displaydeploy.Result{}, errors.New("not used")
}

type fakeKioskController struct {
	request protocol.CommandRequest
}

func (f *fakeKioskController) Publish(_ context.Context, _ string, request protocol.CommandRequest) (webadmin.KioskCommandStatus, error) {
	f.request = request
	return webadmin.KioskCommandStatus{CommandID: "11111111-1111-4111-8111-111111111111", DeviceID: "pi-kiosk", Kind: request.Kind, Sequence: 7, Status: protocol.CommandPublished}, nil
}
func (f *fakeKioskController) Status(context.Context, string) (webadmin.KioskCommandStatus, error) {
	return webadmin.KioskCommandStatus{CommandID: "11111111-1111-4111-8111-111111111111", DeviceID: "pi-kiosk", Kind: f.request.Kind, Sequence: 7, Status: protocol.CommandExecuted, Code: "ok"}, nil
}

// newTestServer brings up a Server bound to a random loopback port
// plus a per-test temp dir for the config and secret backend. The
// returned teardown closes the listener. The URL ends in a slash so
// callers can append path segments without double-slash noise.
func newTestServer(t *testing.T) (*webadmin.Server, string) {
	return newTestServerWithConfig(t, nil)
}

func newTestServerWithConfig(t *testing.T, mutate func(*webadmin.Config)) (*webadmin.Server, string) {
	return newTestServerWithConfigJSON(t, `{
		"schema_version": 1,
		"source_node": {"id": "test-node", "label": "test-node"},
		"listen": {"addr": "127.0.0.1:0", "tls": {"cert": "auto", "key": "auto"}},
		"devices": [],
		"providers": []
	}`, mutate)
}

func newTestServerWithConfigJSON(t *testing.T, configJSON string, mutate func(*webadmin.Config)) (*webadmin.Server, string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	secretDir := filepath.Join(dir, "secrets")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(configJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := configtx.New(context.Background(), configtx.Options{
		ConfigPath: cfgPath, SecretDir: secretDir,
		DataDir: dir, ServiceLabel: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	webCfg := webadmin.Config{
		Service:     svc,
		Addr:        "127.0.0.1:0",
		IdleTimeout: 30 * time.Second,
		Restart:     func(context.Context) error { return nil },
		HealthCheck: func(context.Context) error { return nil },
	}
	if mutate != nil {
		mutate(&webCfg)
	}
	srv, err := webadmin.New(webCfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	// Run in a goroutine; the Server exits when Shutdown is called.
	go func() { _ = srv.Run(context.Background()) }()
	// Allow the listener to accept connections before tests fire
	// requests. 50 ms is well below the Server's ReadTimeout.
	time.Sleep(50 * time.Millisecond)
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	return srv, srv.URL()
}

func doJSON(t *testing.T, method, url, csrf, origin string, body any, ifMatch ...string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if len(ifMatch) > 0 {
		req.Header.Set("If-Match", ifMatch[0])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, raw
}

func TestNewRejectsNonLoopbackBind(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	secretDir := filepath.Join(dir, "secrets")
	if err := os.WriteFile(cfgPath, []byte(`{"schema_version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, _ := configtx.New(context.Background(), configtx.Options{
		ConfigPath: cfgPath, SecretDir: secretDir,
	})
	srv, err := webadmin.New(webadmin.Config{Service: svc, Addr: "0.0.0.0:0"})
	if err != nil {
		// New itself may reject the address; either path is
		// acceptable, but the listener must never bind to a
		// non-loopback interface.
		if !strings.Contains(err.Error(), "loopback") {
			t.Errorf("err = %q, want loopback-related message", err.Error())
		}
		return
	}
	if _, err := srv.Listen(); err == nil {
		t.Fatal("Listen accepted 0.0.0.0 bind")
	} else if !strings.Contains(err.Error(), "loopback") {
		t.Errorf("Listen err = %q, want loopback-related message", err.Error())
	}
}

func TestSecurityHeaders(t *testing.T) {
	_, url := newTestServer(t)
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "no-referrer",
	}
	for k, v := range want {
		if got := resp.Header.Get(k); got != v {
			t.Errorf("header %s = %q, want %q", k, got, v)
		}
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") ||
		!strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("CSP = %q, want default-src 'self' and frame-ancestors 'none'", csp)
	}
}

func TestCSRFBlocksStateChange(t *testing.T) {
	srv, url := newTestServer(t)
	_ = srv
	base := strings.TrimSuffix(url, "/")
	resp, body := doJSON(t, http.MethodPost, base+"/api/draft", "", base, map[string]any{
		"id": "p1", "new_type": "mock", "account_label": "a",
		"region": "global", "interval": "60s", "stale_after": "5m",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403; body=%s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft", "wrong-token", base, map[string]any{
		"id": "p1", "new_type": "mock", "account_label": "a",
		"region": "global", "interval": "60s", "stale_after": "5m",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("wrong token: status = %d, want 403; body=%s", resp.StatusCode, body)
	}
}

func TestOriginEnforced(t *testing.T) {
	srv, url := newTestServer(t)
	_ = srv
	base := strings.TrimSuffix(url, "/")
	resp, body := doJSON(t, http.MethodPost, base+"/api/draft", "any-token", "http://attacker.example", map[string]any{
		"id": "p1", "new_type": "mock", "account_label": "a",
		"region": "global", "interval": "60s", "stale_after": "5m",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign origin: status = %d, want 403; body=%s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft", srv.CSRFToken(), "http://127.0.0.1:1", map[string]any{
		"id": "p1", "new_type": "mock", "account_label": "a",
		"region": "global", "interval": "60s", "stale_after": "5m",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("other loopback origin: status = %d, want 403; body=%s", resp.StatusCode, body)
	}
}

func TestDraftLifecycle(t *testing.T) {
	srv, url := newTestServer(t)
	base := strings.TrimSuffix(url, "/")
	// 1. Create a draft.
	resp, body := doJSON(t, http.MethodPost, base+"/api/draft", srv.CSRFToken(), base, map[string]any{
		"id":            "mock-1",
		"new_type":      "mock",
		"account_label": "demo",
		"region":        "global",
		"interval":      "60s",
		"stale_after":   "5m",
		"mock_fixture":  "examples/mock-fixture.json",
		"enabled":       true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create draft: status = %d, body=%s", resp.StatusCode, body)
	}
	// 2. Get the draft: must contain mock-1.
	resp, body = doJSON(t, http.MethodGet, base+"/api/draft", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get draft: status = %d", resp.StatusCode)
	}
	if !bytes.Contains(body, []byte("mock-1")) {
		t.Errorf("draft body missing mock-1: %s", body)
	}
	// 3. Delete the draft.
	resp, body = doJSON(t, http.MethodDelete, base+"/api/draft", srv.CSRFToken(), base, map[string]any{
		"id": "mock-1",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete draft: status = %d, body=%s", resp.StatusCode, body)
	}
}

func TestExistingProviderCanBeEditedDisabledAndEnabled(t *testing.T) {
	srv, url := newTestServerWithConfigJSON(t, `{
		"schema_version": 1,
		"source_node": {"id": "test-node", "label": "test-node"},
		"listen": {"addr": "127.0.0.1:0", "tls": {"cert": "auto", "key": "auto"}},
		"devices": [],
		"providers": [{
			"id": "deepseek-main", "type": "deepseek_api", "account_label": "old label",
			"region": "global", "interval": "60s", "stale_after": "5m", "enabled": false,
			"secret_ref": "keyring:provider-key:deepseek-main@1"
		}]
	}`, nil)
	base := strings.TrimSuffix(url, "/")
	resp, body := doJSON(t, http.MethodPut, base+"/api/draft", srv.CSRFToken(), base, map[string]any{
		"id": "deepseek-main", "new_type": "deepseek_api", "account_label": "edited label",
		"region": "cn", "interval": "90s", "stale_after": "6m", "enabled": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit draft: status=%d body=%s", resp.StatusCode, body)
	}
	var draft struct {
		Providers []struct {
			ID           string `json:"id"`
			AccountLabel string `json:"account_label"`
			Region       string `json:"region"`
			Interval     string `json:"interval"`
			SecretRef    string `json:"secret_ref"`
			Enabled      bool   `json:"enabled"`
		} `json:"providers"`
		Diff []struct {
			ID string `json:"ID"`
			Op string `json:"Op"`
		} `json:"diff"`
	}
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatal(err)
	}
	if len(draft.Providers) != 1 || draft.Providers[0].AccountLabel != "edited label" ||
		draft.Providers[0].Region != "cn" || draft.Providers[0].Interval != "90s" ||
		draft.Providers[0].SecretRef == "" || len(draft.Diff) != 1 ||
		draft.Diff[0].ID != "deepseek-main" || draft.Diff[0].Op != "modified" {
		t.Fatalf("edited provider = %+v", draft.Providers)
	}

	for _, enabled := range []bool{true, false} {
		resp, body = doJSON(t, http.MethodPut, base+"/api/draft", srv.CSRFToken(), base, map[string]any{
			"id": "deepseek-main", "enabled": enabled,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("toggle enabled=%v: status=%d body=%s", enabled, resp.StatusCode, body)
		}
		if err := json.Unmarshal(body, &draft); err != nil {
			t.Fatal(err)
		}
		if len(draft.Providers) != 1 || draft.Providers[0].Enabled != enabled ||
			draft.Providers[0].AccountLabel != "edited label" || draft.Providers[0].SecretRef == "" {
			t.Fatalf("toggled provider enabled=%v: %+v", enabled, draft.Providers)
		}
	}
}

func TestAntigravityDraftDefaultsAndValidation(t *testing.T) {
	srv, url := newTestServer(t)
	base := strings.TrimSuffix(url, "/")
	edit := map[string]any{"id": "agy-main", "new_type": "antigravity_usage", "account_label": "main"}
	resp, body := doJSON(t, http.MethodPut, base+"/api/draft", srv.CSRFToken(), base, edit)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save draft: status=%d body=%s", resp.StatusCode, body)
	}
	var draft struct {
		Providers []config.ProviderConfig `json:"providers"`
	}
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatal(err)
	}
	if len(draft.Providers) != 1 || draft.Providers[0].Interval != "5m" || draft.Providers[0].StaleAfter != "20m" {
		t.Fatalf("draft defaults = %+v", draft.Providers)
	}
	for field, value := range map[string]string{
		"interval": "60s", "stale_after": "5m", "auth_file": "~/auth.json",
		"secret_ref": "keyring:provider-key:agy-main", "region": "custom",
	} {
		edit[field] = value
		resp, _ := doJSON(t, http.MethodPut, base+"/api/draft", srv.CSRFToken(), base, edit)
		delete(edit, field)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("invalid %s returned HTTP %d", field, resp.StatusCode)
		}
	}
}

func TestDraftRejectsInvalidInterval(t *testing.T) {
	srv, url := newTestServer(t)
	base := strings.TrimSuffix(url, "/")
	resp, body := doJSON(t, http.MethodPost, base+"/api/draft", srv.CSRFToken(), base, map[string]any{
		"id":            "p1",
		"new_type":      "mock",
		"account_label": "a",
		"region":        "global",
		"interval":      "1s",
		"stale_after":   "5m",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400; body=%s", resp.StatusCode, body)
	}
}

func TestConcurrentDraftRequestsAreSerialised(t *testing.T) {
	srv, serverURL := newTestServer(t)
	base := strings.TrimSuffix(serverURL, "/")
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range []string{"concurrent-a", "concurrent-b"} {
		go func(id string) {
			<-start
			body, _ := json.Marshal(map[string]any{
				"id": id, "new_type": "mock", "account_label": id,
				"region": "global", "interval": "60s", "stale_after": "5m",
				"mock_fixture": "missing.json",
			})
			req, reqErr := http.NewRequest(http.MethodPost, base+"/api/draft", bytes.NewReader(body))
			if reqErr != nil {
				results <- reqErr
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", base)
			req.Header.Set("X-CSRF-Token", srv.CSRFToken())
			resp, callErr := http.DefaultClient.Do(req)
			if callErr != nil {
				results <- callErr
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				results <- fmt.Errorf("provider %s status %d", id, resp.StatusCode)
				return
			}
			results <- nil
		}(id)
	}
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	resp, body := doJSON(t, http.MethodGet, base+"/api/draft", "", "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("concurrent-a")) ||
		!bytes.Contains(body, []byte("concurrent-b")) {
		t.Fatalf("concurrent draft lost an update: %s", body)
	}
}

func TestStaticIndex(t *testing.T) {
	_, url := newTestServer(t)
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !bytes.Contains(body, []byte("HomePi Node Admin")) {
		t.Errorf("index page missing title: %s", body)
	}
	for _, marker := range []string{
		`content="#f8fcfb"`,
		`href="#main-content"`,
		`aria-label="Primary navigation"`,
		`id="main-content"`,
		`id="global-feedback"`,
		`id="runtime-signal"`,
		`id="runtime-update"`,
		`id="apply-runtime-hint"`,
		`aria-live="polite"`,
	} {
		if !bytes.Contains(body, []byte(marker)) {
			t.Errorf("index page missing accessible shell marker %q", marker)
		}
	}
	_, review, _ := bytes.Cut(body, []byte(`<article id="draft-card"`))
	review, _, _ = bytes.Cut(review, []byte("</article>"))
	apply := []byte(`id="apply-btn"`)
	if !bytes.Contains(review, apply) || bytes.Count(body, apply) != 1 {
		t.Error("the provider Apply action must be in the pending changes panel")
	}
}

func TestStaticAssetsAreServedFromPublicPaths(t *testing.T) {
	_, serverURL := newTestServer(t)
	base := strings.TrimSuffix(serverURL, "/")
	for _, asset := range []struct {
		path, marker string
	}{
		{"/static/app.css", ".runtime-signal"},
		{"/static/app.js", "Runtime versions aligned"},
		{"/static/rotation-editor.js", "RotationEditor"},
	} {
		resp, err := http.Get(base + asset.path)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil || resp.StatusCode != http.StatusOK ||
			!bytes.Contains(body, []byte(asset.marker)) {
			t.Fatalf("GET %s: status=%d body=%q err=%v",
				asset.path, resp.StatusCode, body, readErr)
		}
	}
}

func TestProviderClientExposesEditToggleAndCancelActions(t *testing.T) {
	_, serverURL := newTestServer(t)
	base := strings.TrimSuffix(serverURL, "/")
	resp, err := http.Get(base + "/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("app.js: status=%d err=%v", resp.StatusCode, readErr)
	}
	for _, marker := range []string{
		"beginProviderEdit(provider)",
		"toggleProvider(provider, toggleButton)",
		"cancel-edit-btn",
		"Leave the secret blank to keep the existing credential",
	} {
		if !bytes.Contains(body, []byte(marker)) {
			t.Errorf("app.js missing provider management marker %q", marker)
		}
	}
}

func TestBootstrapTokenAuthorizesSameOriginMutation(t *testing.T) {
	_, serverURL := newTestServer(t)
	base := strings.TrimSuffix(serverURL, "/")
	resp, body := doJSON(t, http.MethodGet, base+"/api/bootstrap", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bootstrap status=%d body=%s", resp.StatusCode, body)
	}
	var bootstrap map[string]string
	if err := json.Unmarshal(body, &bootstrap); err != nil {
		t.Fatal(err)
	}
	token := bootstrap["csrf_token"]
	if token == "" {
		t.Fatal("bootstrap returned empty CSRF token")
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft", token, base, map[string]any{
		"id": "p1", "new_type": "mock", "account_label": "a",
		"region": "global", "interval": "60s", "stale_after": "5m",
		"mock_fixture": "missing.json",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin mutation status=%d body=%s", resp.StatusCode, body)
	}
}

func TestDraftResponseMasksSecretReferences(t *testing.T) {
	srv, serverURL := newTestServer(t)
	base := strings.TrimSuffix(serverURL, "/")
	fullRef := "keyring:provider-key:account-production-deepseek"
	secret := "candidate-super-secret"
	resp, body := doJSON(t, http.MethodPost, base+"/api/draft", srv.CSRFToken(), base, map[string]any{
		"id": "deepseek-main", "new_type": "deepseek_api", "account_label": "main",
		"region": "global", "interval": "60s", "stale_after": "5m",
		"secret_ref": fullRef, "candidate_secret": secret,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("draft status=%d body=%s", resp.StatusCode, body)
	}
	if bytes.Contains(body, []byte(fullRef)) || bytes.Contains(body, []byte(secret)) {
		t.Fatalf("draft leaked credential data: %s", body)
	}
	if !bytes.Contains(body, []byte("keyring:...")) {
		t.Fatalf("draft omitted masked reference: %s", body)
	}
}

func TestStatusAllowsMissingDisplayCallback(t *testing.T) {
	_, serverURL := newTestServerWithConfig(t, func(cfg *webadmin.Config) {
		cfg.DisplayStatus = nil
	})
	resp, body := doJSON(t, http.MethodGet,
		strings.TrimSuffix(serverURL, "/")+"/api/status", "", "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("Display status source not registered")) {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
}

func TestStatusReportsRedactedRuntimeAlignment(t *testing.T) {
	_, serverURL := newTestServerWithConfig(t, func(cfg *webadmin.Config) {
		cfg.RuntimeStatus = func(context.Context) webadmin.RuntimeSnapshot {
			return webadmin.RuntimeSnapshot{
				State:   "version_mismatch",
				Message: "The installed service uses a different build.",
				Admin: webadmin.BuildSnapshot{
					Version: "0.1.0-dev", Commit: "unknown", Platform: "darwin/arm64",
				},
				Service: webadmin.BuildSnapshot{
					Version: "0.1.0", Commit: "07740bf", Built: "2026-08-11T05:03:26Z",
				},
				ServiceInstalled: true,
				ServiceRunning:   true,
			}
		}
	})
	resp, body := doJSON(t, http.MethodGet,
		strings.TrimSuffix(serverURL, "/")+"/api/status", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	for _, want := range []string{
		`"state":"version_mismatch"`,
		`"version":"0.1.0-dev"`,
		`"commit":"07740bf"`,
		`"service_installed":true`,
		`"service_running":true`,
	} {
		if !bytes.Contains(body, []byte(want)) {
			t.Errorf("runtime response missing %s: %s", want, body)
		}
	}
	for _, forbidden := range []string{
		"/Users/operator/.local/bin/homepi-node",
		"launchctl",
		"ProgramArguments",
	} {
		if bytes.Contains(body, []byte(forbidden)) {
			t.Errorf("runtime response leaked service detail %q: %s", forbidden, body)
		}
	}
}

func TestStatusRuntimeDetectionFailureIsNonBlocking(t *testing.T) {
	_, serverURL := newTestServerWithConfig(t, func(cfg *webadmin.Config) {
		cfg.RuntimeStatus = func(context.Context) webadmin.RuntimeSnapshot {
			return webadmin.RuntimeSnapshot{
				State:   "unavailable",
				Message: "The installed service version could not be checked.",
				Admin:   webadmin.BuildSnapshot{Version: "0.1.0-dev", Commit: "unknown"},
			}
		}
	})
	base := strings.TrimSuffix(serverURL, "/")
	resp, body := doJSON(t, http.MethodGet, base+"/api/status", "", "", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"state":"unavailable"`)) {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, http.MethodGet, base+"/api/draft", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("draft was blocked by runtime detection failure: status=%d body=%s", resp.StatusCode, body)
	}
}

func TestRuntimeUpdateRequiresDisplayedRevisionAndExplicitPost(t *testing.T) {
	revision := strings.Repeat("a", 64)
	calls := 0
	srv, base := newTestServerWithConfig(t, func(c *webadmin.Config) {
		c.RuntimeStatus = func(context.Context) webadmin.RuntimeSnapshot {
			if calls > 0 {
				return webadmin.RuntimeSnapshot{State: "synced"}
			}
			return webadmin.RuntimeSnapshot{State: "version_mismatch", UpdateRevision: revision}
		}
		c.UpdateRuntime = func(_ context.Context, expected string) error {
			if expected != revision {
				return errors.New("stale service version")
			}
			calls++
			return nil
		}
	})
	origin := strings.TrimSuffix(base, "/")
	endpoint := base + "api/runtime/update"
	token, tag := srv.CSRFToken(), fmt.Sprintf("%q", revision)
	get, raw := doJSON(t, http.MethodGet, base+"api/runtime", "", "", nil)
	if get.StatusCode != 200 || !bytes.Contains(raw, []byte(revision)) {
		t.Fatalf("runtime status=%d %s", get.StatusCode, raw)
	}
	for _, tc := range []struct {
		method, token, origin, tag string
		body                       any
		want                       int
	}{
		{http.MethodGet, "", "", "", nil, 405},
		{http.MethodPost, "", origin, tag, struct{}{}, 403},
		{http.MethodPost, token, "https://other.invalid", tag, struct{}{}, 403},
		{http.MethodPost, token, origin, "", struct{}{}, 428},
		{http.MethodPost, token, origin, tag, map[string]string{"path": "other"}, 400},
		{http.MethodPost, token, origin, fmt.Sprintf("%q", strings.Repeat("b", 64)), struct{}{}, 409},
	} {
		resp, body := doJSON(t, tc.method, endpoint, tc.token, tc.origin, tc.body, tc.tag)
		if resp.StatusCode != tc.want || calls != 0 {
			t.Fatalf("request: got %d %s, calls=%d, want %d", resp.StatusCode, body, calls, tc.want)
		}
	}
	resp, body := doJSON(t, http.MethodPost, endpoint, token, origin, struct{}{}, tag)
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"state":"synced"`)) || calls != 1 {
		t.Fatalf("update status=%d %s calls=%d", resp.StatusCode, body, calls)
	}
}

func TestRuntimeStatusTracksAnUpdateAcrossRequests(t *testing.T) {
	for _, outcome := range []string{"synced", "update_failed"} {
		t.Run(outcome, func(t *testing.T) {
			revision := strings.Repeat("a", 64)
			started, finish := make(chan struct{}), make(chan struct{})
			probing, releaseProbe := make(chan struct{}), make(chan struct{})
			unblock, cancel := context.WithCancel(t.Context())
			defer cancel()
			var healthy, holdNextProbe atomic.Bool
			srv, base := newTestServerWithConfig(t, func(c *webadmin.Config) {
				c.RuntimeStatus = func(context.Context) webadmin.RuntimeSnapshot {
					synced := healthy.Load()
					if holdNextProbe.Swap(false) {
						close(probing)
						select {
						case <-releaseProbe:
						case <-unblock.Done():
						}
					}
					if synced {
						return webadmin.RuntimeSnapshot{State: "synced"}
					}
					return webadmin.RuntimeSnapshot{State: "version_mismatch", UpdateRevision: revision}
				}
				c.UpdateRuntime = func(context.Context, string) error {
					close(started)
					select {
					case <-finish:
					case <-unblock.Done():
						return unblock.Err()
					}
					if outcome == "update_failed" {
						return errors.New("Previous build restored.")
					}
					healthy.Store(true)
					return nil
				}
			})
			post := func() (*http.Response, []byte) {
				return doJSON(t, http.MethodPost, base+"api/runtime/update", srv.CSRFToken(),
					strings.TrimSuffix(base, "/"), struct{}{}, fmt.Sprintf("%q", revision))
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				post()
			}()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("update did not start")
			}
			readStatus := func() webadmin.RuntimeSnapshot {
				_, body := doJSON(t, http.MethodGet, base+"api/runtime", "", "", nil)
				var status webadmin.RuntimeSnapshot
				if err := json.Unmarshal(body, &status); err != nil {
					t.Fatal(err)
				}
				return status
			}
			if current := readStatus(); current.State != "syncing" || current.UpdateRevision != "" {
				t.Fatalf("in-flight status offered another update: %+v", current)
			}
			if resp, body := post(); resp.StatusCode != 409 || !bytes.Contains(body, []byte(`"state":"syncing"`)) {
				t.Fatalf("concurrent post: %d %s", resp.StatusCode, body)
			}
			holdNextProbe.Store(true)
			late := make(chan webadmin.RuntimeSnapshot, 1)
			go func() { late <- readStatus() }()
			<-probing
			close(finish)
			<-done
			close(releaseProbe)
			if stale := <-late; stale.State != "syncing" || stale.UpdateRevision != "" {
				t.Fatalf("a delayed probe restored the old action: %+v", stale)
			}
			final := readStatus()
			if final.State != outcome || (outcome == "update_failed" && (final.UpdateRevision != revision || final.Message != "Previous build restored.")) {
				t.Fatalf("reopened status after %s: %+v", outcome, final)
			}
		})
	}
}

func TestApplyRequiresTestAndRunsConfiguredServiceCallbacks(t *testing.T) {
	var restarts, checks int
	srv, serverURL := newTestServerWithConfig(t, func(cfg *webadmin.Config) {
		cfg.Restart = func(context.Context) error { restarts++; return nil }
		cfg.HealthCheck = func(context.Context) error { checks++; return nil }
	})
	base := strings.TrimSuffix(serverURL, "/")
	fixture, err := filepath.Abs("../../examples/mock-fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	resp, body := doJSON(t, http.MethodPost, base+"/api/draft", srv.CSRFToken(), base, map[string]any{
		"id": "mock-apply", "new_type": "mock", "account_label": "main",
		"region": "global", "interval": "60s", "stale_after": "5m",
		"mock_fixture": fixture,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("draft status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft/apply", srv.CSRFToken(), base, map[string]any{})
	if resp.StatusCode != http.StatusConflict || restarts != 0 || checks != 0 {
		t.Fatalf("untested apply status=%d restart/check=%d/%d body=%s",
			resp.StatusCode, restarts, checks, body)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft/test", srv.CSRFToken(), base,
		map[string]any{"id": "mock-apply"})
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"class":""`)) {
		t.Fatalf("test status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, http.MethodPut, base+"/api/draft", srv.CSRFToken(), base,
		map[string]any{"id": "mock-apply", "interval": "61s"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit after test status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft/apply", srv.CSRFToken(), base, map[string]any{})
	if resp.StatusCode != http.StatusConflict || restarts != 0 || checks != 0 {
		t.Fatalf("stale test apply status=%d restart/check=%d/%d body=%s",
			resp.StatusCode, restarts, checks, body)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft/test", srv.CSRFToken(), base,
		map[string]any{"id": "mock-apply"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retest status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft/apply", srv.CSRFToken(), base, map[string]any{})
	if resp.StatusCode != http.StatusOK || restarts != 1 || checks != 1 {
		t.Fatalf("tested apply status=%d restart/check=%d/%d body=%s",
			resp.StatusCode, restarts, checks, body)
	}
}

func TestApplyProviderRemovalsWithoutProviderTest(t *testing.T) {
	var restarts, checks atomic.Int32
	srv, serverURL := newTestServerWithConfigJSON(t, `{
		"schema_version": 1,
		"source_node": {"id": "test-node"},
		"listen": {"addr": "127.0.0.1:0"},
		"devices": [],
		"providers": [
			{"id":"first","type":"mock","account_label":"First","region":"global","mock_fixture":"/tmp/first.json","interval":"60s","stale_after":"5m"},
			{"id":"second","type":"mock","account_label":"Second","region":"global","mock_fixture":"/tmp/second.json","interval":"60s","stale_after":"5m"}
		]
	}`, func(cfg *webadmin.Config) {
		cfg.Restart = func(context.Context) error { restarts.Add(1); return nil }
		cfg.HealthCheck = func(context.Context) error { checks.Add(1); return nil }
	})
	base := strings.TrimSuffix(serverURL, "/")
	draftRequest := func(method, path string, body any, result any) {
		t.Helper()
		resp, data := doJSON(t, method, base+"/api/draft"+path, srv.CSRFToken(), base, body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s /api/draft%s status=%d body=%s", method, path, resp.StatusCode, data)
		}
		if err := json.Unmarshal(data, result); err != nil {
			t.Fatal(err)
		}
	}
	var draft struct {
		Pending   bool `json:"has_pending"`
		Diff      []configtx.DiffEntry
		Providers []struct{ ID string }
	}
	ids := []string{"first", "second"}
	for _, id := range ids {
		draftRequest(http.MethodDelete, "", map[string]string{"id": id}, &draft)
	}
	if !draft.Pending || len(draft.Diff) != len(ids) || restarts.Load() != 0 || checks.Load() != 0 {
		t.Fatalf("staged draft=%+v restarts=%d checks=%d", draft, restarts.Load(), checks.Load())
	}
	for i, diff := range draft.Diff {
		if diff.Op != configtx.DiffRemoved || diff.ID != ids[i] {
			t.Fatalf("unexpected staged change: %+v", diff)
		}
	}
	var applied struct {
		Removed   []string `json:"removed_providers"`
		Healthy   bool
		Restarted bool
	}
	draftRequest(http.MethodPost, "/apply", struct{}{}, &applied)
	slices.Sort(applied.Removed)
	if !slices.Equal(applied.Removed, ids) || !applied.Healthy || !applied.Restarted || restarts.Load() != 1 || checks.Load() != 1 {
		t.Fatalf("apply=%+v restarts=%d checks=%d", applied, restarts.Load(), checks.Load())
	}
	draftRequest(http.MethodGet, "", nil, &draft)
	if draft.Pending || len(draft.Diff) != 0 || len(draft.Providers) != 0 {
		t.Fatalf("draft after Apply=%+v", draft)
	}
}

func TestIdleTimeoutResetsOnRequestActivity(t *testing.T) {
	_, serverURL := newTestServerWithConfig(t, func(cfg *webadmin.Config) {
		cfg.IdleTimeout = 300 * time.Millisecond
	})
	time.Sleep(200 * time.Millisecond)
	resp, err := http.Get(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	time.Sleep(120 * time.Millisecond)
	resp, err = http.Get(serverURL)
	if err != nil {
		t.Fatalf("server closed despite recent request activity: %v", err)
	}
	_ = resp.Body.Close()
}

func TestPathTraversalRejected(t *testing.T) {
	_, url := newTestServer(t)
	base := strings.TrimSuffix(url, "/")
	resp, err := http.Get(base + "/../etc/passwd")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Errorf("path traversal returned 200")
	}
}

func TestHostSpoofAndAPIQueryAreRejected(t *testing.T) {
	srv, serverURL := newTestServer(t)
	base := strings.TrimSuffix(serverURL, "/")
	req, _ := http.NewRequest(http.MethodGet, base+"/api/status", nil)
	req.Host = "attacker.example"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("spoofed Host status=%d", resp.StatusCode)
	}
	resp, body := doJSON(t, http.MethodGet, base+"/api/status?api_key=not-a-real-secret", "", "", nil)
	if resp.StatusCode != http.StatusBadRequest || bytes.Contains(body, []byte("not-a-real-secret")) {
		t.Fatalf("query status=%d body=%s", resp.StatusCode, body)
	}
	_ = srv
}

func TestJSONDepthUnknownFieldsAndMutationRateAreBounded(t *testing.T) {
	srv, serverURL := newTestServerWithConfig(t, func(cfg *webadmin.Config) { cfg.MaxMutationsPerMinute = 3 })
	base := strings.TrimSuffix(serverURL, "/")
	deep := strings.Repeat("[", 17) + strings.Repeat("]", 17)
	req, _ := http.NewRequest(http.MethodPost, base+"/api/draft/test", strings.NewReader(deep))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", base)
	req.Header.Set("X-CSRF-Token", srv.CSRFToken())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("deep JSON status=%d", resp.StatusCode)
	}

	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/test", srv.CSRFToken(), base, map[string]any{"id": "missing", "unexpected": "value"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d", resp.StatusCode)
	}

	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/test", srv.CSRFToken(), base, map[string]any{"id": "missing"})
	if resp.StatusCode == http.StatusTooManyRequests {
		t.Fatal("third mutation was limited too early")
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/draft/test", srv.CSRFToken(), base, map[string]any{"id": "missing"})
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" {
		t.Fatalf("rate status=%d retry=%q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}

func TestProviderApplyReportsDisplayPendingWhenPiIsOffline(t *testing.T) {
	srv, serverURL := newTestServerWithConfig(t, func(cfg *webadmin.Config) { cfg.DisplayManager = offlineDisplayManager{} })
	base := strings.TrimSuffix(serverURL, "/")
	resp, body := doJSON(t, http.MethodPost, base+"/api/draft", srv.CSRFToken(), base, map[string]any{
		"id": "disabled-mock", "new_type": "mock", "account_label": "disabled", "region": "global",
		"interval": "60s", "stale_after": "5m", "mock_fixture": "/tmp/not-read-while-disabled.json", "enabled": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("draft status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, http.MethodPost, base+"/api/draft/apply", srv.CSRFToken(), base, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("apply status=%d body=%s", resp.StatusCode, body)
	}
	var result struct {
		DisplaySync string `json:"display_sync"`
		Healthy     bool   `json:"healthy"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if result.DisplaySync != "pending" || !result.Healthy {
		t.Fatalf("result=%+v", result)
	}
}

func TestDisplayDraftRejectsAnotherTabsRevision(t *testing.T) {
	srv, url := newTestServerWithConfig(t, func(c *webadmin.Config) {
		c.DisplayManager = testedDisplayManager{}
	})
	base := strings.TrimSuffix(url, "/")
	for _, op := range []struct{ method, path string }{
		{http.MethodPut, "profile"}, {http.MethodPost, "test"}, {http.MethodPost, "apply"},
	} {
		resp, raw := doJSON(t, op.method, base+"/api/display/"+op.path, srv.CSRFToken(), base, struct{}{}, `"older"`)
		if resp.StatusCode != http.StatusConflict || !bytes.Contains(raw, []byte("draft changed")) {
			t.Fatalf("%s stale revision: %d %s", op.path, resp.StatusCode, raw)
		}
	}
	resp, raw := doJSON(t, http.MethodPost, base+"/api/display/test", srv.CSRFToken(), base, struct{}{}, `"current"`)
	if resp.StatusCode != http.StatusOK || !bytes.Contains(raw, []byte(`"revision":"current"`)) {
		t.Fatalf("current revision: %d %s", resp.StatusCode, raw)
	}
}

func TestDisplayPageCatalogMatchesRotationAndRemoteControl(t *testing.T) {
	_, url := newTestServer(t)
	resp, raw := doJSON(t, http.MethodGet, strings.TrimSuffix(url, "/")+"/api/display/pages", "", "", nil)
	var pages []ui.PageInfo
	if err := json.Unmarshal(raw, &pages); err != nil || resp.StatusCode != http.StatusOK || len(pages) != 7 {
		t.Fatalf("page catalog: status=%d err=%v body=%s", resp.StatusCode, err, raw)
	}
	seen := make(map[ui.Page]bool)
	titles := map[ui.Page]string{
		ui.PageHome: "Home", ui.PageCoding: "Token Plan", ui.PageAPI: "API Balance", ui.PageOpenClash: "OpenClash",
		ui.PageHomeLab: "HomeLab", ui.PageServices: "Services", ui.PageSystem: "System",
	}
	for _, page := range pages {
		parsed, err := ui.ParsePage(string(page.ID))
		if err != nil || parsed != page.ID || seen[page.ID] {
			t.Fatalf("invalid catalog entry: %+v", page)
		}
		seen[page.ID] = true
		if page.Title != titles[page.ID] || page.Description == "" || (page.ID == ui.PageCoding && page.TerminalTitle != "Overview") {
			t.Fatalf("screen presentation: %+v", page)
		}
		params, _ := json.Marshal(protocol.PageCommandParams{PageID: string(page.ID)})
		req := protocol.CommandRequest{Kind: protocol.CommandShowPage, Params: params, Priority: protocol.PriorityNormal, TTLSeconds: 30}
		if err := protocol.ValidateCommandRequest(req); err != nil {
			t.Fatalf("show_page %s: %v", page.ID, err)
		}
		switch page.ID {
		case ui.PageHome, ui.PageOpenClash:
			if page.Persistent || !page.Native || page.DefaultSeconds <= 0 {
				t.Fatalf("special page metadata: %+v", page)
			}
		default:
			if !page.Persistent || page.DefaultSeconds != 0 {
				t.Fatalf("data page metadata: %+v", page)
			}
		}
	}
}

func TestKioskControlMapsFixedActionsAndPollsRedactedStatus(t *testing.T) {
	controller := &fakeKioskController{}
	srv, serverURL := newTestServerWithConfig(t, func(cfg *webadmin.Config) {
		cfg.DisplayManager = controlDisplayManager{}
		cfg.KioskControl = controller
	})
	base := strings.TrimSuffix(serverURL, "/")
	resp, body := doJSON(t, http.MethodPost, base+"/api/display/control", srv.CSRFToken(), base, map[string]any{
		"action": "show_page", "page_id": "API", "duration_seconds": 5,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("publish status=%d body=%s", resp.StatusCode, body)
	}
	if controller.request.Kind != protocol.CommandShowPage {
		t.Fatalf("kind=%q", controller.request.Kind)
	}
	params, err := protocol.DecodeCommandParams[protocol.PageCommandParams](controller.request.Params)
	if err != nil || params.PageID != "API" || params.DurationSeconds != 5 {
		t.Fatalf("params=%+v err=%v", params, err)
	}
	resp, body = doJSON(t, http.MethodGet, base+"/api/display/control/11111111-1111-4111-8111-111111111111", "", "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"status":"executed"`) {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/display/control", srv.CSRFToken(), base, map[string]any{
		"action": "show_message", "text": "bad\nmessage", "severity": "info", "duration_seconds": 5,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("control character status=%d", resp.StatusCode)
	}
	resp, _ = doJSON(t, http.MethodPost, base+"/api/display/control", "", base, map[string]any{"action": "next_page"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing csrf status=%d", resp.StatusCode)
	}
	valid := []map[string]any{
		{"action": "next_page", "duration_seconds": 5},
		{"action": "previous_page", "duration_seconds": 5},
		{"action": "set_rotation", "enabled": true, "interval_seconds": 5, "duration_seconds": 5},
		{"action": "refresh_data", "connector_ids": []string{"mock"}},
		{"action": "show_message", "text": "hello", "severity": "warning", "duration_seconds": 5},
		{"action": "set_brightness", "level": 50},
	}
	for _, input := range valid {
		resp, body = doJSON(t, http.MethodPost, base+"/api/display/control", srv.CSRFToken(), base, input)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("action=%v status=%d body=%s", input["action"], resp.StatusCode, body)
		}
	}
}

func TestKioskControlRejectsInvalidCommandIDAndUnknownFields(t *testing.T) {
	controller := &fakeKioskController{}
	srv, serverURL := newTestServerWithConfig(t, func(cfg *webadmin.Config) {
		cfg.DisplayManager = controlDisplayManager{}
		cfg.KioskControl = controller
	})
	base := strings.TrimSuffix(serverURL, "/")
	resp, _ := doJSON(t, http.MethodPost, base+"/api/display/control", srv.CSRFToken(), base, map[string]any{"action": "next_page", "shell": "id"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d", resp.StatusCode)
	}
	resp, _ = doJSON(t, http.MethodGet, base+"/api/display/control/not-a-command", "", "", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid command ID status=%d", resp.StatusCode)
	}
}
