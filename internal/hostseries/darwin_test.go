package hostseries

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestDarwinLoad(t *testing.T) {
	for _, tt := range []struct {
		raw  string
		want float64
	}{
		{"{ 2.58 2.49 3.17 }\n", 2.58},
		{"\t{ 0.00 0.01 0 } \n", 0},
	} {
		if got := parseDarwinLoad(tt.raw); got == nil || *got != tt.want {
			t.Errorf("parse %q = %v, want %g", tt.raw, got, tt.want)
		}
	}
	for _, raw := range []string{
		"", "{ }", "{ 1.0 2.0 }", "1.0 2.0 3.0", "{ 1.0 2.0 3.0 4.0 }",
		"{ 1,0 2.0 3.0 }", "{ -0.00 2.0 3.0 }", "{ 0.1 NaN 2.0 }", "{ Inf 2.0 3.0 }",
		"{ 0x1p0 2.0 3.0 }", "{ 5e1 2.0 3.0 }", "{ 2.0 3.0 4.0 }\n{ 2.0 3.0 4.0 }",
		"{ " + strings.Repeat("9", 310) + " 0.0 0.0 }",
	} {
		if got := parseDarwinLoad(raw); got != nil {
			t.Errorf("accepted invalid load output %q", raw)
		}
	}
}

func TestDarwinVM(t *testing.T) {
	raw := `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                                   313285.
"Translation faults":                     4616569774.
Pageins:                                   113778391.
Pageouts:                                     764975.
Swapins:                                     6315614.
Swapouts:                                   11463160.
`
	p, s := parseDarwinVM(raw)
	if p == nil || s == nil || *p != 764975 || *s != 11463160 {
		t.Fatalf("could not parse macOS counters: %v, %v", p, s)
	}
	for _, raw := range []string{
		"",
		"Pageins: 12.\nSwapins: 34.\n",
		"Pageouts: 18446744073709551616.\nSwapouts: -1.\n",
		"Pageouts: +1.\nSwapouts: 1.0.\n",
		"Pageouts: 2\nSwapouts: 3. trailing\n",
		"Pageouts: 1.\nPageouts: 2.\nSwapouts: 3.\nSwapouts: 3.\n",
	} {
		if p, s := parseDarwinVM(raw); p != nil || s != nil {
			t.Errorf("accepted missing, invalid or ambiguous fields: %q", raw)
		}
	}
	p, s = parseDarwinVM("Pageouts: nonsense\nSwapouts: 0.\n")
	if p != nil || s == nil || *s != 0 {
		t.Fatalf("bad pageouts must not erase the observed zero swapouts: %v, %v", p, s)
	}
	p, s = parseDarwinVM("Pageouts: 18446744073709551615.\n")
	if p == nil || *p != math.MaxUint64 || s != nil {
		t.Fatalf("valid wide pageouts and absent swapouts: %v, %v", p, s)
	}
}

func TestCaptureDarwinIndependentSources(t *testing.T) {
	got := captureDarwin(context.Background(), func(ctx context.Context, path string, args ...string) string {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("probe has no deadline")
		}
		switch path {
		case "/usr/bin/vm_stat":
			if len(args) != 0 {
				t.Error("unexpected vm_stat arguments")
			}
			return "Swapouts: 0.\n"
		case "/usr/sbin/sysctl":
			if !slices.Equal(args, []string{"-n", "vm.loadavg"}) {
				t.Error("unexpected sysctl arguments")
			}
			return "" // unavailable
		default:
			t.Errorf("unexpected probe %q", path)
			return ""
		}
	})
	b, err := json.Marshal(got)
	if err != nil || string(b) != `{"swapouts":0}` {
		t.Fatalf("unavailable counters must not appear as zero: %s (%v)", b, err)
	}
}

func TestDarwinOutputCap(t *testing.T) {
	var b darwinOutput
	if n, err := b.Write(make([]byte, darwinMaxOutput)); n != darwinMaxOutput || err != nil {
		t.Fatalf("at cap: %d (%v)", n, err)
	}
	if n, err := b.Write([]byte("X")); n != 0 || err == nil || b.buf.Len() != darwinMaxOutput {
		t.Fatalf("overflow: %d (%v); %d accumulated", n, err, b.buf.Len())
	}
	// io.Copy must not bypass Write via a promoted Buffer.ReadFrom.
	b.buf.Reset()
	r := struct{ io.Reader }{strings.NewReader(strings.Repeat("x", darwinMaxOutput+1))}
	if _, err := io.Copy(&b, r); err == nil || b.buf.Len() > darwinMaxOutput {
		t.Fatalf("uncapped stream: %v; %d accumulated", err, b.buf.Len())
	}
}

func TestReadingValidate(t *testing.T) {
	for _, bad := range []float64{-1, math.Copysign(0, -1), math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := (Reading{Load1: &bad}).Validate(); err == nil {
			t.Errorf("accepted invalid load average %v", bad)
		}
	}
	zero := 0.0
	for _, good := range []Reading{{}, {Load1: &zero}} {
		if err := good.Validate(); err != nil {
			t.Errorf("rejected valid reading %+v: %v", good, err)
		}
	}
}
