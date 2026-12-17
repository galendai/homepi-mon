package localinput_test

import (
	"encoding/binary"
	"sync/atomic"
	"testing"
	"time"

	"github.com/galendai/homepi-mon/internal/localinput"
	"github.com/galendai/homepi-mon/internal/ui"
)

func keyMaskWith(codes ...uint16) []byte {
	mask := make([]byte, 96)
	for _, code := range codes {
		mask[code/8] |= 1 << (code % 8)
	}
	return mask
}

func TestDeviceMatchingExcludesTouchscreenHDMIAndPowerMixups(t *testing.T) {
	keyMap := localinput.DefaultKeyMap()

	if !localinput.MatchesDisplayButtons("button@5", "gpio-keys/input0", keyMaskWith(localinput.KeyF13), keyMap) {
		t.Fatal("expected gpio-key F13 device to match display buttons")
	}
	if !localinput.MatchesDisplayButtons("USB Macro Pad", "usb-3f980000.usb-1.2/input0",
		keyMaskWith(localinput.KeyF13, localinput.KeyF14, localinput.KeyF17), keyMap) {
		t.Fatal("expected USB keypad exposing F13..F17 to match display buttons")
	}
	if localinput.MatchesDisplayButtons("ADS7846 Touchscreen", "spi0.1/input0", keyMaskWith(localinput.KeyF13), keyMap) {
		t.Fatal("touchscreen must never match display buttons")
	}
	if localinput.MatchesDisplayButtons("vc4-hdmi", "vc4-hdmi/input0", keyMaskWith(localinput.KeyF13, localinput.KeyPower), keyMap) {
		t.Fatal("vc4-hdmi must never match display buttons")
	}
	if localinput.MatchesDisplayButtons("shutdown_button@15", "gpio-keys/input0", keyMaskWith(localinput.KeyPower), keyMap) {
		t.Fatal("shutdown button must never match display buttons")
	}
	if localinput.MatchesDisplayButtons("hybrid-device", "gpio-keys/input0", keyMaskWith(localinput.KeyF13, localinput.KeyPower), keyMap) {
		t.Fatal("device exposing KEY_POWER must not be grabbed by display buttons")
	}

	if !localinput.MatchesPowerButton("soc:shutdown_button@15", "gpio-keys/input0", keyMaskWith(localinput.KeyPower)) {
		t.Fatal("expected gpio-shutdown device to match power button")
	}
	if localinput.MatchesPowerButton("vc4-hdmi", "vc4-hdmi/input0", keyMaskWith(localinput.KeyPower)) {
		t.Fatal("vc4-hdmi CEC must not match GPIO power button")
	}
	if localinput.MatchesPowerButton("button@5", "gpio-keys/input0", keyMaskWith(localinput.KeyF13)) {
		t.Fatal("display button without KEY_POWER must not match power button")
	}
}

func TestDebouncerFiltersReleaseRepeatBounceAndAllowsDifferentKeys(t *testing.T) {
	d := localinput.NewDebouncer(localinput.DefaultKeyMap(), 150*time.Millisecond)
	t0 := time.Unix(1000, 0)

	// Key release and autorepeat are ignored.
	if _, ok := d.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyF13, Value: 0}, t0); ok {
		t.Fatal("key-up should be ignored")
	}
	if _, ok := d.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyF13, Value: 2}, t0); ok {
		t.Fatal("autorepeat should be ignored")
	}

	// First press accepted.
	act, ok := d.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyF13, Value: 1}, t0)
	if !ok || act.Kind != localinput.ActionHoldPage || act.Page != ui.PageHome {
		t.Fatalf("first press = (%+v, %v), want HOME hold", act, ok)
	}
	// Mechanical bounce 30ms later dropped.
	if _, ok := d.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyF13, Value: 1}, t0.Add(30*time.Millisecond)); ok {
		t.Fatal("bounce within cooldown should be dropped")
	}
	// Pressing a different key 40ms later is accepted immediately.
	act, ok = d.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyF17, Value: 1}, t0.Add(40*time.Millisecond))
	if !ok || act.Kind != localinput.ActionToggleHold {
		t.Fatalf("different key = (%+v, %v), want toggle hold", act, ok)
	}
	// Same key after cooldown passes.
	if _, ok := d.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyF13, Value: 1}, t0.Add(150*time.Millisecond)); !ok {
		t.Fatal("press after cooldown should be accepted")
	}
}

func TestDecodeEventTail(t *testing.T) {
	var raw [8]byte
	binary.LittleEndian.PutUint16(raw[0:2], localinput.EvKey)
	binary.LittleEndian.PutUint16(raw[2:4], localinput.KeyF16)
	binary.LittleEndian.PutUint32(raw[4:8], 1)

	ev, ok := localinput.DecodeEventTail(raw[:])
	if !ok || ev.Type != localinput.EvKey || ev.Code != localinput.KeyF16 || ev.Value != 1 {
		t.Fatalf("decoded = (%+v, %v)", ev, ok)
	}
	if _, ok := localinput.DecodeEventTail(raw[:4]); ok {
		t.Fatal("short slice should fail decode")
	}
}

func TestHoldDetectorRequiresContinuousHold(t *testing.T) {
	var count atomic.Int32
	done := make(chan struct{}, 1)
	detector := localinput.NewHoldDetector(localinput.KeyPower, 60*time.Millisecond, func() {
		count.Add(1)
		select {
		case done <- struct{}{}:
		default:
		}
	})
	defer detector.Stop()

	// Short tap released before threshold must not trigger.
	detector.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyPower, Value: 1})
	time.Sleep(20 * time.Millisecond)
	detector.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyPower, Value: 0})
	time.Sleep(70 * time.Millisecond)
	if count.Load() != 0 {
		t.Fatalf("short press triggered %d times, want 0", count.Load())
	}

	// Continuous hold with autorepeat triggers exactly once.
	detector.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyPower, Value: 1})
	time.Sleep(25 * time.Millisecond)
	detector.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyPower, Value: 2})
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("continuous hold did not trigger")
	}
	// Further presses after trigger do not re-fire.
	detector.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyPower, Value: 0})
	detector.Handle(localinput.RawEvent{Type: localinput.EvKey, Code: localinput.KeyPower, Value: 1})
	time.Sleep(80 * time.Millisecond)
	if count.Load() != 1 {
		t.Fatalf("trigger count = %d, want 1", count.Load())
	}
}
