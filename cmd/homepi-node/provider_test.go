package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/galendai/homepi-mon/internal/config"
)

func TestProviderEditParsesAllFieldsInOneFlagSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := validCommandConfig()
	cfg.Providers = []config.ProviderConfig{{
		ID: "mock-demo", Type: "mock", AccountLabel: "demo", Region: "global",
		Interval: "60s", StaleAfter: "5m", Enabled: boolPtr(true),
		MockFixture: "fixture.json",
	}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := providerEdit([]string{
		"-config", path, "-id", "mock-demo", "-interval", "10s", "-enabled", "false",
	}); err != nil {
		t.Fatal(err)
	}
	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Providers[0].Interval != "10s" || got.Providers[0].IsEnabled() {
		t.Fatalf("provider was not edited: %+v", got.Providers[0])
	}
}

func TestProviderAddDoesNotAcceptSecretArgv(t *testing.T) {
	if err := providerAdd([]string{"-secret", "plaintext"}); err == nil {
		t.Fatal("provider add accepted a plaintext -secret argv flag")
	}
}

func TestReadProviderSecretUsesEnvironmentOrStdin(t *testing.T) {
	t.Setenv("HOMEPI_PROVIDER_SECRET", "from-env")
	got, err := readProviderSecret(false, bytes.NewBufferString("ignored"))
	if err != nil || got != "from-env" {
		t.Fatalf("environment secret = %q, err=%v", got, err)
	}

	t.Setenv("HOMEPI_PROVIDER_SECRET", "")
	got, err = readProviderSecret(true, bytes.NewBufferString("from-stdin\n"))
	if err != nil || got != "from-stdin" {
		t.Fatalf("stdin secret = %q, err=%v", got, err)
	}
}

func TestExampleConfigStartsWithoutPlaceholderDevice(t *testing.T) {
	var cfg config.Config
	if err := json.Unmarshal([]byte(exampleConfig()), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Devices) != 0 {
		t.Fatalf("example config contains placeholder devices: %+v", cfg.Devices)
	}
	if len(cfg.Providers) != 0 {
		t.Fatalf("example config contains placeholder providers: %+v", cfg.Providers)
	}
}

func TestProviderAddCodexUsesAuthFileWithoutSecretRef(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	authPath := filepath.Join(t.TempDir(), "auth.json")
	if err := validCommandConfig().Save(path); err != nil {
		t.Fatal(err)
	}
	if err := providerAdd([]string{
		"-config", path, "-id", "codex-main", "-type", "codex_usage",
		"-account-label", "main", "-auth-file", authPath,
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Providers[0]
	if got.SecretRef != "" || got.AuthFile != authPath {
		t.Fatalf("Codex provider credential config = %+v", got)
	}
}

func TestProviderAddGrokUsesAuthFileWithoutSecretRef(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	authPath := filepath.Join(t.TempDir(), "auth.json")
	if err := validCommandConfig().Save(path); err != nil {
		t.Fatal(err)
	}
	if err := providerAdd([]string{
		"-config", path, "-id", "grok-main", "-type", "grok_usage",
		"-account-label", "main", "-auth-file", authPath,
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Providers[0]
	if got.SecretRef != "" || got.AuthFile != authPath {
		t.Fatalf("Grok provider credential config = %+v", got)
	}
}

func TestProviderAddUsesDefaultSecretRefWithoutNewSecret(t *testing.T) {
	t.Setenv("HOMEPI_PROVIDER_SECRET", "")
	path := filepath.Join(t.TempDir(), "config.json")
	if err := validCommandConfig().Save(path); err != nil {
		t.Fatal(err)
	}
	if err := providerAdd([]string{
		"-config", path, "-id", "deepseek-main", "-type", "deepseek_api",
		"-account-label", "main",
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Providers[0].SecretRef; got != "keyring:provider-key:deepseek-main" {
		t.Fatalf("default secret_ref = %q", got)
	}
}

func TestProviderAddAntigravity(t *testing.T) {
	for _, tc := range []struct {
		name, interval, stale string
		flags                 []string
	}{
		{"defaults", "5m", "20m", nil},
		{"explicit schedule", "7m", "19m", []string{"-interval", "7m", "-stale-after", "19m"}},
		{"explicit generic interval", "", "", []string{"-interval", "60s"}},
		{"explicit generic stale", "", "", []string{"-stale-after", "5m"}},
		{"auth file", "", "", []string{"-auth-file", "~/auth.json"}},
		{"secret reference", "", "", []string{"-secret-ref", "keyring:provider-key:agy-main"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := validCommandConfig().Save(path); err != nil {
				t.Fatal(err)
			}
			args := []string{"-config", path, "-id", "agy-main", "-type", "antigravity_usage", "-account-label", "main"}
			err := providerAdd(append(args, tc.flags...))
			if tc.interval == "" {
				if err == nil {
					t.Fatalf("accepted flags %v", tc.flags)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			p := cfg.Providers[0]
			if p.Interval != tc.interval || p.StaleAfter != tc.stale || p.SecretRef != "" || p.AuthFile != "" {
				t.Fatalf("saved provider = %+v", p)
			}
		})
	}
}

func TestAntigravityStatusLineCommandIsGone(t *testing.T) {
	if err := run([]string{"antigravity-statusline"}); err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("antigravity-statusline = %v", err)
	}
}

func TestProviderTestCollectsAntigravityFromCLI(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("Antigravity CLI collection requires macOS or Linux")
	}
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s' '" + `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"buckets":[
			{"id":"gemini-5h","remaining_fraction":0.84,"reset_time":"2027-01-01T00:00:00Z"},
			{"id":"gemini-weekly","remaining_fraction":0.45,"reset_time":"2027-01-04T00:00:00Z"},
			{"id":"3p-weekly","remaining_fraction":0.25,"reset_time":"2027-01-04T00:00:00Z"}]}]}}}` + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOMEPI_SECRET_DIR", filepath.Join(dir, "secrets"))
	path := filepath.Join(dir, "config.json")
	if err := validCommandConfig().Save(path); err != nil {
		t.Fatal(err)
	}
	args := []string{"provider", "test", "-config", path, "-id", "agy-main"}
	if err := run([]string{"provider", "add", "-config", path, "-id", "agy-main", "-type", "antigravity_usage", "-account-label", "main"}); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err != nil {
		t.Fatalf("provider test with a working CLI: %v", err)
	}
}
