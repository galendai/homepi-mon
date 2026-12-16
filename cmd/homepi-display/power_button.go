package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/galendai/homepi-mon/internal/localinput"
)

const (
	minPowerHold    = 200 * time.Millisecond
	maxPowerHold    = 10 * time.Second
	maxFBBlankBytes = 4 << 20
)

type powerCommandRunner func(ctx context.Context, name string, args ...string) error

func runFixedPowerCommand(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %v: %w (%s)", name, args, err, string(out))
	}
	return nil
}

func powerButton(args []string) error {
	fs := flag.NewFlagSet("power-button", flag.ContinueOnError)
	hold := fs.Duration("hold", localinput.DefaultPowerHold, "continuous hold duration required to trigger poweroff")
	verbose := fs.Bool("verbose", false, "log at debug level")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("power-button accepts no positional arguments")
	}
	if *hold < minPowerHold || *hold > maxPowerHold {
		return fmt.Errorf("power-button: -hold must be between %s and %s", minPowerHold, maxPowerHold)
	}
	log := newLogger(*verbose)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Info("power button listener started", "hold", hold.String())
	if !localinput.WatchPowerButton(ctx, *hold, log) {
		return nil
	}
	log.Info("power button hold threshold reached; initiating safe shutdown")
	return executeSafePowerOff(context.Background(), log, runFixedPowerCommand, blankFramebuffer)
}

func executeSafePowerOff(ctx context.Context, log *slog.Logger, runCmd powerCommandRunner, blank func() error) error {
	stopCtx, stopCancel := context.WithTimeout(ctx, 10*time.Second)
	defer stopCancel()
	if err := runCmd(stopCtx, "/bin/systemctl", "stop", "homepi-display.service"); err != nil {
		log.Warn("could not stop homepi-display before poweroff", "error", err.Error())
	}
	if blank != nil {
		if err := blank(); err != nil {
			log.Warn("could not blank framebuffer before poweroff", "error", err.Error())
		}
	}
	powerCtx, powerCancel := context.WithTimeout(ctx, 15*time.Second)
	defer powerCancel()
	return runCmd(powerCtx, "/bin/systemctl", "poweroff")
}

func blankFramebuffer() error {
	var lastErr error
	for _, device := range []string{"/dev/fb0", "/dev/fb1"} {
		err := zeroFramebufferFile(device)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func zeroFramebufferFile(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	chunk := make([]byte, 64<<10)
	written := 0
	for written < maxFBBlankBytes {
		remaining := maxFBBlankBytes - written
		buf := chunk
		if remaining < len(buf) {
			buf = chunk[:remaining]
		}
		n, err := f.Write(buf)
		written += n
		if err != nil {
			// Framebuffer devices return ENOSPC or EOF once the mapped pixel
			// buffer has been filled.
			if written > 0 {
				return nil
			}
			return err
		}
		if n < len(buf) {
			return nil
		}
	}
	return nil
}
