//go:build linux

package localinput

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	iocWrite = 1
	iocRead  = 2

	evKeyBitsBytes = 96 // covers KEY_MAX (0x2ff = 767)
	evNameBytes    = 256
)

func ioc(dir, typ, nr, size uintptr) uintptr {
	return (dir << 30) | (size << 16) | (typ << 8) | nr
}

var (
	ioctlEVIOCGNAME = ioc(iocRead, 'E', 0x06, evNameBytes)
	ioctlEVIOCGPHYS = ioc(iocRead, 'E', 0x07, evNameBytes)
	ioctlEVIOCGBIT  = ioc(iocRead, 'E', 0x20+EvKey, evKeyBitsBytes)
	ioctlEVIOCGRAB  = ioc(iocWrite, 'E', 0x90, 4)

	timevalSize    = int(unsafe.Sizeof(syscall.Timeval{}))
	inputEventSize = timevalSize + 8
)

// WatchButtons discovers matching Linux evdev display-button devices, grabs
// them to prevent console leakage, and emits debounced actions on the returned
// channel until ctx is cancelled. It never fails kiosk startup when hardware
// or permissions are unavailable.
func WatchButtons(ctx context.Context, log *slog.Logger) <-chan Action {
	out := make(chan Action, 16)
	if log == nil {
		log = slog.Default()
	}
	keyMap := DefaultKeyMap()
	debouncer := NewDebouncer(keyMap, DefaultDebounce)
	go watchEvdev(ctx, log, "/dev/input", true, func(name, phys string, keyMask []byte) bool {
		return MatchesDisplayButtons(name, phys, keyMask, keyMap)
	}, func(ev RawEvent) {
		if action, ok := debouncer.Handle(ev, time.Now()); ok {
			select {
			case out <- action:
			default:
			}
		}
	}, func() {
		close(out)
	})
	return out
}

// WatchPowerButton blocks until a GPIO shutdown button emitting KEY_POWER is
// held continuously for hold, or until ctx is cancelled. It returns true when
// the hold threshold was reached.
func WatchPowerButton(ctx context.Context, hold time.Duration, log *slog.Logger) bool {
	if log == nil {
		log = slog.Default()
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	triggered := make(chan struct{}, 1)
	detector := NewHoldDetector(KeyPower, hold, func() {
		select {
		case triggered <- struct{}{}:
		default:
		}
		cancel()
	})
	defer detector.Stop()

	done := make(chan struct{})
	go watchEvdev(watchCtx, log, "/dev/input", false, MatchesPowerButton, detector.Handle, func() {
		close(done)
	})

	<-done
	select {
	case <-triggered:
		return true
	default:
		return false
	}
}

func watchEvdev(ctx context.Context, log *slog.Logger, dir string, grab bool,
	match func(name, phys string, keyMask []byte) bool, onEvent func(RawEvent), onExit func()) {
	defer onExit()

	var (
		mu         sync.Mutex
		active     = make(map[string]struct{})
		wg         sync.WaitGroup
		loggedDeny bool
		loggedNone bool
	)

	scan := func() {
		paths, err := filepath.Glob(filepath.Join(dir, "event*"))
		if err != nil {
			return
		}
		sort.Strings(paths)
		var permDenied int
		for _, path := range paths {
			mu.Lock()
			_, open := active[path]
			mu.Unlock()
			if open {
				continue
			}
			f, name, phys, grabbed, err := openMatchingEvdev(path, grab, match)
			if err != nil {
				if errors.Is(err, os.ErrPermission) {
					permDenied++
				}
				continue
			}
			if f == nil {
				continue
			}
			mu.Lock()
			active[path] = struct{}{}
			mu.Unlock()
			if grab && !grabbed {
				log.Warn("local input device opened without exclusive grab", "path", path, "name", name)
			}
			log.Info("local input device attached", "path", path, "name", name, "phys", phys, "grabbed", grabbed)
			wg.Add(1)
			go func(devPath string, file *os.File) {
				defer wg.Done()
				defer func() {
					_ = file.Close()
					mu.Lock()
					delete(active, devPath)
					mu.Unlock()
				}()
				readEvdevLoop(ctx, file, onEvent)
			}(path, f)
		}
		mu.Lock()
		count := len(active)
		mu.Unlock()
		if count == 0 && permDenied > 0 && !loggedDeny {
			loggedDeny = true
			log.Warn("local input devices inaccessible; continuing without physical buttons", "denied", permDenied)
		} else if count == 0 && permDenied == 0 && !loggedNone {
			loggedNone = true
			log.Debug("no matching local input devices found yet")
		}
	}

	scan()
	ticker := time.NewTicker(DefaultRescanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-ticker.C:
			scan()
		}
	}
}

func openMatchingEvdev(path string, grab bool, match func(name, phys string, keyMask []byte) bool) (*os.File, string, string, bool, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", "", false, err
	}
	f := os.NewFile(uintptr(fd), path)
	if f == nil {
		_ = syscall.Close(fd)
		return nil, "", "", false, errors.New("invalid fd")
	}

	name, _ := ioctlString(uintptr(fd), ioctlEVIOCGNAME)
	phys, _ := ioctlString(uintptr(fd), ioctlEVIOCGPHYS)
	var keyMask [evKeyBitsBytes]byte
	if err := ioctlBytes(uintptr(fd), ioctlEVIOCGBIT, keyMask[:]); err != nil {
		_ = f.Close()
		return nil, "", "", false, nil
	}
	if !match(name, phys, keyMask[:]) {
		_ = f.Close()
		return nil, "", "", false, nil
	}
	grabbed := false
	if grab {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlEVIOCGRAB, uintptr(1))
		grabbed = errno == 0
	}
	return f, name, phys, grabbed, nil
}

func readEvdevLoop(ctx context.Context, file *os.File, onEvent func(RawEvent)) {
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = file.SetReadDeadline(time.Now())
			_ = file.Close()
		case <-done:
		}
	}()

	buf := make([]byte, inputEventSize*16)
	for {
		n, err := file.Read(buf)
		if n > 0 {
			for off := 0; off+inputEventSize <= n; off += inputEventSize {
				if ev, ok := DecodeEventTail(buf[off+timevalSize : off+inputEventSize]); ok {
					onEvent(ev)
				}
			}
		}
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) && ctx.Err() == nil {
				continue
			}
			return
		}
	}
}

func ioctlString(fd, req uintptr) (string, error) {
	var buf [evNameBytes]byte
	if err := ioctlBytes(fd, req, buf[:]); err != nil {
		return "", err
	}
	raw := string(buf[:])
	if i := strings.IndexByte(raw, 0); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw), nil
}

func ioctlBytes(fd, req uintptr, buf []byte) error {
	if len(buf) == 0 {
		return nil
	}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return errno
	}
	return nil
}
