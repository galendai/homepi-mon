package kioskunit

import (
	"strings"
	"testing"
)

func TestDietPiUnitSecurityAndRecoveryContract(t *testing.T) {
	required := []string{
		"EnvironmentFile=/etc/homepi-display/environment",
		"ExecStart=/usr/local/bin/homepi-display run",
		"SupplementaryGroups=video input",
		"Conflicts=getty@tty1.service", "After=getty@tty1.service",
		"StandardInput=null", "TTYPath=/dev/tty1", "Restart=on-failure",
		"RestartSec=10s", "StartLimitBurst=5", "WantedBy=multi-user.target",
	}
	for _, item := range required {
		if !strings.Contains(SystemdUnit, item) {
			t.Errorf("unit missing %q", item)
		}
	}
	for _, forbidden := range []string{"HOMEPI_DEVICE_TOKEN=", "--token", "-token"} {
		if strings.Contains(SystemdUnit, forbidden) {
			t.Errorf("unit contains forbidden token material %q", forbidden)
		}
	}
	powerRequired := []string{
		"ExecStart=/usr/local/bin/homepi-display power-button",
		"StandardInput=null",
		"NoNewPrivileges=yes",
		"PrivateNetwork=yes",
		"ProtectHome=yes",
		"ProtectSystem=strict",
		"WantedBy=multi-user.target",
	}
	for _, item := range powerRequired {
		if !strings.Contains(PowerButtonSystemdUnit, item) {
			t.Errorf("power unit missing %q", item)
		}
	}
	if !strings.Contains(ButtonsUdevRule, `ATTRS{phys}=="gpio-keys/*"`) ||
		!strings.Contains(ButtonsUdevRule, `GROUP="homepi-display"`) {
		t.Fatalf("unexpected udev rule: %q", ButtonsUdevRule)
	}
	if !strings.Contains(EnvironmentExample, "chmod 0600") ||
		!strings.Contains(EnvironmentExample, "HOMEPI_DEVICE_TOKEN=REPLACE_") ||
		!strings.Contains(EnvironmentExample, "HOMEPI_DISPLAY_STYLE=rich") ||
		!strings.Contains(EnvironmentExample, "HOMEPI_PAGE_ORDER=CODING,API,HOMELAB,SERVICES,SYSTEM") ||
		!strings.Contains(EnvironmentExample, "HOMEPI_PAGE_DWELL_SECONDS=CODING:15") ||
		!strings.Contains(EnvironmentExample, "HOMEPI_HOME_ONLY=false") {
		t.Fatal("environment template does not document secure token injection")
	}
}
