package hostseries

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Reading contains system-wide observations, not activity attributed to
// PostgreSQL. Pageouts and Swapouts are cumulative counts of pages, not
// bytes. Nil means the source did not provide the metric; zero is observed.
type Reading struct {
	Load1    *float64 `json:"load1,omitempty"`
	Pageouts *uint64  `json:"pageouts,omitempty"`
	Swapouts *uint64  `json:"swapouts,omitempty"`
}

func (r Reading) Validate() error {
	if v := r.Load1; v != nil && (math.Signbit(*v) || math.IsNaN(*v) || math.IsInf(*v, 0)) {
		return fmt.Errorf("load1 must be finite and nonnegative")
	}
	return nil
}

const (
	darwinProbeTimeout = 150 * time.Millisecond
	darwinWaitDelay    = 20 * time.Millisecond
	darwinMaxOutput    = 8192
	darwinSysctl       = "/usr/sbin/sysctl"
	darwinVMStat       = "/usr/bin/vm_stat"
)

// Capture is a bounded, unprivileged probe. Any unavailable field is left
// absent. Off Darwin the evidence can still be decoded, but not collected.
func Capture(ctx context.Context) Reading {
	if runtime.GOOS != "darwin" {
		return Reading{}
	}
	return captureDarwin(ctx, darwinRun)
}

func captureDarwin(ctx context.Context, run func(context.Context, string, ...string) string) Reading {
	ctx, cancel := context.WithTimeout(ctx, darwinProbeTimeout)
	defer cancel()
	var load *float64
	var pageouts, swapouts *uint64
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		load = parseDarwinLoad(run(ctx, darwinSysctl, "-n", "vm.loadavg"))
	}()
	go func() {
		defer wg.Done()
		pageouts, swapouts = parseDarwinVM(run(ctx, darwinVMStat))
	}()
	wg.Wait()
	return Reading{Load1: load, Pageouts: pageouts, Swapouts: swapouts}
}

type darwinOutput struct{ buf bytes.Buffer }

func (b *darwinOutput) Write(p []byte) (int, error) {
	if len(p) > darwinMaxOutput-b.buf.Len() {
		return 0, errors.New("host probe output exceeds limit")
	}
	return b.buf.Write(p)
}

func darwinRun(ctx context.Context, path string, args ...string) string {
	var stdout darwinOutput
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"LC_ALL=C", "LANG=C"}
	cmd.Stdout = &stdout
	cmd.WaitDelay = darwinWaitDelay
	if err := cmd.Run(); err != nil {
		return ""
	}
	return stdout.buf.String()
}

func parseDarwinLoad(s string) *float64 {
	// sysctl emits the 1-, 5-, and 15-minute averages in braces.
	fields := strings.Fields(s)
	if len(fields) != 5 || fields[0] != "{" || fields[4] != "}" {
		return nil
	}
	var result float64
	for i, field := range fields[1:4] {
		whole, frac, dot := strings.Cut(field, ".")
		if !darwinDigits(whole) || (dot && !darwinDigits(frac)) {
			return nil
		}
		v, err := strconv.ParseFloat(field, 64)
		if err != nil || math.IsInf(v, 0) {
			return nil
		}
		if i == 0 {
			result = v
		}
	}
	return &result
}

func parseDarwinVM(s string) (pageouts, swapouts *uint64) {
	var sawPageouts, sawSwapouts bool
	for _, line := range strings.Split(s, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch key {
		case "Pageouts":
			if sawPageouts {
				pageouts = nil
			} else {
				pageouts = parseDarwinCounter(value)
			}
			sawPageouts = true
		case "Swapouts":
			if sawSwapouts {
				swapouts = nil
			} else {
				swapouts = parseDarwinCounter(value)
			}
			sawSwapouts = true
		}
	}
	return pageouts, swapouts
}

func parseDarwinCounter(s string) *uint64 {
	num, ok := strings.CutSuffix(strings.TrimSpace(s), ".")
	if !ok || !darwinDigits(num) {
		return nil
	}
	v, err := strconv.ParseUint(num, 10, 64)
	if err != nil {
		return nil
	}
	return &v
}

func darwinDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
