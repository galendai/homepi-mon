package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/galendai/homepi-mon/internal/localinput"
	"github.com/galendai/homepi-mon/internal/protocol"
	"github.com/galendai/homepi-mon/internal/remotecontrol"
	"github.com/galendai/homepi-mon/internal/ui"
)

func TestExecuteSafePowerOffOrderAndFallback(t *testing.T) {
	var calls []string
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := executeSafePowerOff(context.Background(), log, func(_ context.Context, name string, args ...string) error {
		calls = append(calls, name+" "+joinArgs(args))
		return nil
	}, func() error {
		calls = append(calls, "blank-fb")
		return nil
	})
	if err != nil {
		t.Fatalf("executeSafePowerOff failed: %v", err)
	}
	want := []string{
		"/bin/systemctl stop homepi-display.service",
		"blank-fb",
		"/bin/systemctl poweroff",
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}

	// Stop and blank errors must not prevent systemctl poweroff.
	calls = nil
	err = executeSafePowerOff(context.Background(), log, func(_ context.Context, name string, args ...string) error {
		calls = append(calls, name+" "+joinArgs(args))
		if len(args) > 0 && args[0] == "stop" {
			return errors.New("unit already inactive")
		}
		return nil
	}, func() error {
		calls = append(calls, "blank-fb")
		return errors.New("no fb0")
	})
	if err != nil {
		t.Fatalf("executeSafePowerOff failed when stop/blank errored: %v", err)
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls after non-fatal errors = %v, want %v", calls, want)
	}
}

func TestZeroFramebufferFileWritesAllZeros(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fb0")
	initial := bytes.Repeat([]byte{0xAA}, 307200)
	if err := os.WriteFile(path, initial, 0o600); err != nil {
		t.Fatal(err)
	}
	// Open a file that stops at existing size by writing to a regular file:
	// zeroFramebufferFile caps writes at maxFBBlankBytes and overwrites from 0.
	if err := zeroFramebufferFile(path); err != nil {
		t.Fatalf("zeroFramebufferFile failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < len(initial) || !bytes.Equal(got[:len(initial)], make([]byte, len(initial))) {
		t.Fatalf("framebuffer prefix was not zeroed (len=%d)", len(got))
	}
}

func TestApplyLocalActionClearsRemoteNoticeAndControlsRouter(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	config, err := ui.SelectRotationPages(ui.DefaultRotationConfig(), "HOME,CODING,API,OPENCLASH")
	if err != nil {
		t.Fatal(err)
	}
	router := ui.NewSubsetRouter(config, now)
	controller, err := remotecontrol.New(remotecontrol.Options{
		DataDir: t.TempDir(), DeviceID: "pi-kiosk", SourceNode: "dev-mac",
		Router: router, Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	params, err := json.Marshal(protocol.MessageCommandParams{
		Text: "Notice active", Severity: "info", DurationSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	controller.Handle(context.Background(), protocol.DisplayCommand{
		SchemaMajor: protocol.CommandSchemaMajor,
		CommandID:   "123e4567-e89b-42d3-a456-000000000001",
		DeviceID:    "pi-kiosk",
		Kind:        protocol.CommandShowMessage,
		Params:      params,
		IssuedAt:    now,
		ExpiresAt:   now.Add(30 * time.Second),
		Priority:    protocol.PriorityHigh,
		Sequence:    1,
	})
	if controller.Notice(now) == nil {
		t.Fatal("expected remote notice before local button press")
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	applyLocalAction(localinput.Action{Kind: localinput.ActionHoldPage, Page: ui.PageOpenClash, Code: localinput.KeyF16},
		router, controller, now.Add(time.Second), log)
	if controller.Notice(now.Add(time.Second)) != nil {
		t.Fatal("local button did not dismiss active remote notice")
	}
	if page := router.Update(now.Add(time.Hour)); page != ui.PageOpenClash || router.RotationEnabled() {
		t.Fatalf("after hold action: page=%s rotation=%v", page, router.RotationEnabled())
	}

	applyLocalAction(localinput.Action{Kind: localinput.ActionToggleHold, Code: localinput.KeyF17},
		router, controller, now.Add(time.Hour+time.Second), log)
	if !router.RotationEnabled() {
		t.Fatal("toggle hold did not resume automatic rotation")
	}
}

func joinArgs(args []string) string {
	out := ""
	for i, arg := range args {
		if i > 0 {
			out += " "
		}
		out += arg
	}
	return out
}
