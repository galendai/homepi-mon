// Package localinput discovers and reads optional local physical buttons over
// Linux evdev. Missing hardware or inaccessible device nodes degrade silently
// so the kiosk remains strictly fail-open (ADR-008).
package localinput

import (
	"encoding/binary"
	"strings"
	"sync"
	"time"

	"github.com/galendai/homepi-mon/internal/ui"
)

// Linux input event constants from uapi/linux/input-event-codes.h.
const (
	EvKey = 0x01

	KeyPower uint16 = 116
	KeyF13   uint16 = 183
	KeyF14   uint16 = 184
	KeyF15   uint16 = 185
	KeyF16   uint16 = 186
	KeyF17   uint16 = 187
)

const (
	// DefaultDebounce guards against mechanical switch bounce on gpio-key
	// overlays whose Linux default debounce interval is only 5ms.
	DefaultDebounce = 150 * time.Millisecond
	// DefaultPowerHold is the continuous press duration required before
	// triggering a safe system shutdown.
	DefaultPowerHold = 1500 * time.Millisecond
	// DefaultRescanInterval controls how often Linux evdev nodes are rechecked
	// for newly attached or reopened button devices.
	DefaultRescanInterval = 5 * time.Second
)

// ActionKind identifies a local physical button action.
type ActionKind string

const (
	ActionHoldPage   ActionKind = "hold_page"
	ActionToggleHold ActionKind = "toggle_hold"
)

// Action is a decoded, debounced local button action for the kiosk loop.
type Action struct {
	Kind ActionKind
	Page ui.Page
	Code uint16
}

// RawEvent represents the architecture-independent fields of Linux input_event.
type RawEvent struct {
	Type  uint16
	Code  uint16
	Value int32
}

// DecodeEventTail decodes the final 8 bytes (type, code, value) of a Linux
// input_event record.
func DecodeEventTail(tail []byte) (RawEvent, bool) {
	if len(tail) < 8 {
		return RawEvent{}, false
	}
	return RawEvent{
		Type:  binary.LittleEndian.Uint16(tail[0:2]),
		Code:  binary.LittleEndian.Uint16(tail[2:4]),
		Value: int32(binary.LittleEndian.Uint32(tail[4:8])),
	}, true
}

// DefaultKeyMap maps the five dedicated page/hold keys on Pin 29..37.
func DefaultKeyMap() map[uint16]Action {
	return map[uint16]Action{
		KeyF13: {Kind: ActionHoldPage, Page: ui.PageHome, Code: KeyF13},
		KeyF14: {Kind: ActionHoldPage, Page: ui.PageCoding, Code: KeyF14},
		KeyF15: {Kind: ActionHoldPage, Page: ui.PageAPI, Code: KeyF15},
		KeyF16: {Kind: ActionHoldPage, Page: ui.PageOpenClash, Code: KeyF16},
		KeyF17: {Kind: ActionToggleHold, Code: KeyF17},
	}
}

// HasKeyBit reports whether keycode bit code is set in a Linux EVIOCGBIT(EV_KEY) mask.
func HasKeyBit(mask []byte, code uint16) bool {
	idx := int(code / 8)
	if idx < 0 || idx >= len(mask) {
		return false
	}
	return mask[idx]&(1<<(code%8)) != 0
}

// MatchesDisplayButtons reports whether an evdev device should be opened and
// grabbed by homepi-display for local page control. Touchscreens, HDMI CEC
// receivers, and shutdown buttons are explicitly excluded.
func MatchesDisplayButtons(name, phys string, keyMask []byte, keyMap map[uint16]Action) bool {
	lowerName := strings.ToLower(name)
	lowerPhys := strings.ToLower(phys)
	for _, blocked := range []string{"touchscreen", "hdmi", "shutdown"} {
		if strings.Contains(lowerName, blocked) || strings.Contains(lowerPhys, blocked) {
			return false
		}
	}
	// Never grab a power-key device so shutdown buttons remain owned by the
	// dedicated power-button service.
	if HasKeyBit(keyMask, KeyPower) {
		return false
	}
	for code := range keyMap {
		if HasKeyBit(keyMask, code) {
			return true
		}
	}
	return false
}

// MatchesPowerButton reports whether an evdev device is a GPIO shutdown button
// emitting KEY_POWER. HDMI CEC inputs (vc4-hdmi) are excluded.
func MatchesPowerButton(name, phys string, keyMask []byte) bool {
	if !HasKeyBit(keyMask, KeyPower) {
		return false
	}
	lowerName := strings.ToLower(name)
	lowerPhys := strings.ToLower(phys)
	if strings.Contains(lowerName, "hdmi") || strings.Contains(lowerPhys, "hdmi") ||
		strings.Contains(lowerName, "touchscreen") || strings.Contains(lowerPhys, "touchscreen") {
		return false
	}
	return strings.HasPrefix(lowerPhys, "gpio-keys/") || strings.Contains(lowerName, "shutdown")
}

// Debouncer filters key-up, autorepeat, unmapped keys and per-key mechanical bounce.
type Debouncer struct {
	mu       sync.Mutex
	keyMap   map[uint16]Action
	cooldown time.Duration
	lastSeen map[uint16]time.Time
}

// NewDebouncer constructs a key-down debouncer for keyMap.
func NewDebouncer(keyMap map[uint16]Action, cooldown time.Duration) *Debouncer {
	copied := make(map[uint16]Action, len(keyMap))
	for k, v := range keyMap {
		copied[k] = v
	}
	if cooldown < 0 {
		cooldown = 0
	}
	return &Debouncer{
		keyMap:   copied,
		cooldown: cooldown,
		lastSeen: make(map[uint16]time.Time, len(copied)),
	}
}

// Handle inspects one raw Linux input event and returns the mapped Action when
// it is a non-bounced key-down event.
func (d *Debouncer) Handle(ev RawEvent, now time.Time) (Action, bool) {
	if ev.Type != EvKey || ev.Value != 1 {
		return Action{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	action, ok := d.keyMap[ev.Code]
	if !ok {
		return Action{}, false
	}
	if prev, seen := d.lastSeen[ev.Code]; seen && d.cooldown > 0 && now.Sub(prev) < d.cooldown {
		return Action{}, false
	}
	d.lastSeen[ev.Code] = now
	return action, true
}

// HoldDetector fires once when targetCode stays continuously pressed for hold.
type HoldDetector struct {
	mu         sync.Mutex
	targetCode uint16
	hold       time.Duration
	pressed    bool
	triggered  bool
	timer      *time.Timer
	onTrigger  func()
}

// NewHoldDetector creates a continuous-hold detector for targetCode.
func NewHoldDetector(targetCode uint16, hold time.Duration, onTrigger func()) *HoldDetector {
	if hold <= 0 {
		hold = DefaultPowerHold
	}
	return &HoldDetector{
		targetCode: targetCode,
		hold:       hold,
		onTrigger:  onTrigger,
	}
}

// Handle processes a raw key event. Value 1 starts the hold timer, value 0
// cancels it, and value 2 (autorepeat) leaves an active hold timer running.
func (h *HoldDetector) Handle(ev RawEvent) {
	if ev.Type != EvKey || ev.Code != h.targetCode {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.triggered {
		return
	}
	switch ev.Value {
	case 1:
		if h.pressed {
			return
		}
		h.pressed = true
		h.timer = time.AfterFunc(h.hold, h.fire)
	case 0:
		h.pressed = false
		if h.timer != nil {
			h.timer.Stop()
			h.timer = nil
		}
	}
}

// Stop cancels any pending hold timer.
func (h *HoldDetector) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pressed = false
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
}

func (h *HoldDetector) fire() {
	h.mu.Lock()
	if !h.pressed || h.triggered {
		h.mu.Unlock()
		return
	}
	h.triggered = true
	h.timer = nil
	cb := h.onTrigger
	h.mu.Unlock()
	if cb != nil {
		cb()
	}
}
