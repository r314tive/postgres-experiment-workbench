//go:build darwin || linux

package evidencearchive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func payload(t *testing.T, headers ...tar.Header) []byte {
	t.Helper()
	var raw bytes.Buffer
	writer := tar.NewWriter(&raw)
	for _, h := range headers {
		h.Format = tar.FormatPAX
		if err := writer.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := writer.Write(bytes.Repeat([]byte("X"), int(h.Size))); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

func compressed(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	if _, err := gz.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func fixture(t *testing.T, data []byte) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "evidence.tar.gz")
	if err := os.WriteFile(name, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func regular(name string) tar.Header {
	return tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 3}
}

func directory(name string) tar.Header {
	return tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o755}
}

func checkRejected(t *testing.T, path string, budget limits) {
	t.Helper()
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	err := verify(path, func(string) error {
		t.Fatal("verifier invoked on invalid archive")
		return nil
	}, budget)
	if err == nil {
		t.Fatal("accepted invalid archive")
	}
	if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
		t.Fatalf("private staging cleanup: %v %v", entries, err)
	}
}

func TestVerifyImplicitAndExplicitTrees(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		name := "root/dir/" + strings.Repeat("x", 126) + "-é.json"
		headers := []tar.Header{regular(name), regular("root/dir/a"), regular("root/b")}
		if explicit {
			headers = append([]tar.Header{directory("root"), directory("root/dir")}, headers...)
			for i := range headers {
				headers[i].Uname, headers[i].Gname = "root", "root"
			}
		}
		data := compressed(t, payload(t, headers...))
		input := fixture(t, data)
		for _, callbackFailure := range []bool{false, true} {
			var stage string
			refusal := errors.New("invalid inventory")
			err := Verify(input, func(root string) error {
				if stage != "" || !filepath.IsAbs(root) || filepath.Base(root) != "root" {
					t.Fatalf("unexpected callback %q", root)
				}
				stage = filepath.Dir(root)
				for path, mode := range map[string]os.FileMode{stage: os.ModeDir | 0o700, root: os.ModeDir | 0o755, filepath.Join(root, "dir"): os.ModeDir | 0o755, filepath.Join(stage, name): 0o644} {
					info, err := os.Lstat(path)
					if err != nil || info.Mode() != mode {
						t.Fatalf("unexpected mode %q: %v %v", path, info, err)
					}
				}
				if got, err := os.ReadFile(filepath.Join(stage, name)); err != nil || string(got) != "XXX" {
					t.Fatalf("file payload changed: %q %v", got, err)
				}
				if callbackFailure {
					return refusal
				}
				return nil
			})
			if stage == "" || (callbackFailure && !errors.Is(err, refusal)) || (!callbackFailure && err != nil) {
				t.Fatalf("explicit=%t stage=%q callbackFailure=%t err=%v", explicit, stage, callbackFailure, err)
			}
			if _, err := os.Stat(stage); !os.IsNotExist(err) {
				t.Fatalf("private staging remains: %v", err)
			}
			if got, err := os.ReadFile(input); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("source archive modified: %v", err)
			}
		}
	}
}

func TestVerifyRejectsUnsafeEntries(t *testing.T) {
	a := regular("root/a")
	root := directory("root")
	for name, headers := range map[string][]tar.Header{
		"empty":                  nil,
		"no files":               {root},
		"top-level file":         {regular("a")},
		"multiple roots":         {a, regular("root2/a")},
		"absolute":               {regular("/etc/outside")},
		"dot":                    {regular("root/./a")},
		"dot-dot":                {regular("root/b/../../outside")},
		"backslash":              {regular("root/..\\outside")},
		"drive":                  {regular("C:/x")},
		"empty component":        {regular("root//a")},
		"control":                {regular("root/b\na")},
		"symlink":                {{Name: "root/s", Typeflag: tar.TypeSymlink, Linkname: "../../outside", Mode: 0o644}},
		"hardlink":               {a, {Name: "root/h", Typeflag: tar.TypeLink, Linkname: a.Name, Mode: 0o644}},
		"fifo":                   {{Name: "root/pipe", Typeflag: tar.TypeFifo, Mode: 0o644}},
		"device":                 {{Name: "root/blk", Typeflag: tar.TypeBlock, Mode: 0o644}},
		"duplicate regular":      {a, a},
		"duplicate directory":    {root, root, a},
		"file parent":            {a, regular("root/a/b")},
		"directory parent":       {regular("root/a/b"), a},
		"mixed":                  {a, directory("root/b")},
		"absent explicit parent": {root, regular("root/dir/a")},
		"special mode":           {{Name: "root/setuid", Typeflag: tar.TypeReg, Mode: 0o4644}},
		"executable":             {{Name: "root/exe", Typeflag: tar.TypeReg, Mode: 0o755}},
		"wrong directory mode":   {{Name: "root/", Typeflag: tar.TypeDir, Mode: 0o777}, a},
		"hidden PAX metadata":    {{Name: "root/a", Typeflag: tar.TypeReg, Mode: 0o644, PAXRecords: map[string]string{"VENDOR.extra": "x"}}},
		"oversize path":          {regular("root/" + strings.Repeat("a", 4096))},
		"deep path":              {regular("root/" + strings.Repeat("p/", 63) + "a")},
	} {
		t.Run(name, func(t *testing.T) {
			checkRejected(t, fixture(t, compressed(t, payload(t, headers...))), archiveLimits)
		})
	}
}

func TestVerifyRejectsInvalidFraming(t *testing.T) {
	raw := payload(t, regular("root/a"))
	gz := compressed(t, raw)
	badCRC := bytes.Clone(gz)
	badCRC[len(gz)-8] ^= 0xff
	badPadding := bytes.Clone(raw)
	badPadding[515] = 1
	for name, data := range map[string][]byte{
		"empty file":          nil,
		"bad magic":           []byte("bad archive"),
		"truncated gzip":      gz[:len(gz)-1],
		"checksum":            badCRC,
		"truncated body":      compressed(t, raw[:514]),
		"zero end blocks":     compressed(t, raw[:len(raw)-1024]),
		"one end block":       compressed(t, raw[:len(raw)-512]),
		"partial end":         compressed(t, raw[:len(raw)-1]),
		"nonzero padding":     compressed(t, badPadding),
		"trailing tar bytes":  compressed(t, append(bytes.Clone(raw), 0)),
		"second tar":          compressed(t, append(bytes.Clone(raw), raw...)),
		"trailing gzip bytes": append(bytes.Clone(gz), 0),
		"second gzip":         append(bytes.Clone(gz), gz...),
	} {
		t.Run(name, func(t *testing.T) { checkRejected(t, fixture(t, data), archiveLimits) })
	}
}

func TestVerifyBudgetsIncludeImplicitParentsAndTarFraming(t *testing.T) {
	raw := payload(t, regular("root/a/b"))
	data := compressed(t, raw)
	input := fixture(t, data)
	exact := limits{compressed: int64(len(data)), expanded: int64(len(raw)), file: 3, entries: 3, depth: 3, path: 8, names: 4 + 6 + 8}
	if err := verify(input, func(string) error { return nil }, exact); err != nil {
		t.Fatalf("exact limits: %v", err)
	}
	for _, restrict := range []func(*limits){
		func(l *limits) { l.compressed-- },
		func(l *limits) { l.expanded-- },
		func(l *limits) { l.file-- },
		func(l *limits) { l.entries-- },
		func(l *limits) { l.depth-- },
		func(l *limits) { l.path-- },
		func(l *limits) { l.names-- },
	} {
		b := exact
		restrict(&b)
		checkRejected(t, input, b)
	}
	b := archiveLimits
	b.expanded = 4096
	bomb := regular("root/large")
	bomb.Size = 1 << 20
	checkRejected(t, fixture(t, compressed(t, payload(t, bomb))), b)
}

func TestVerifyRejectsUnsafeSourceOrRebinding(t *testing.T) {
	data := compressed(t, payload(t, regular("root/a")))
	input := fixture(t, data)
	link := filepath.Join(t.TempDir(), "symlink")
	if err := os.Symlink(input, link); err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, pipe, filepath.Dir(input)} {
		checkRejected(t, path, archiveLimits)
	}
	if err := Verify(input, nil); err == nil {
		t.Fatal("missing callback accepted")
	}
	replacement := fixture(t, data)
	err := Verify(input, func(string) error {
		if err := os.Rename(replacement, input); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	if err == nil {
		t.Fatal("source replacement accepted")
	}
}

func TestHeaderFrameRejectsMetadataOverflow(t *testing.T) {
	frame := headerFrame{capture: true}
	if _, err := io.Copy(&frame, bytes.NewReader(make([]byte, 8193))); err == nil {
		t.Fatal("unbounded metadata")
	}
}

func TestVerifyDoesNotRemoveReplacedStage(t *testing.T) {
	input := fixture(t, compressed(t, payload(t, regular("root/a"))))
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	var sentinel string
	err := Verify(input, func(root string) error {
		stage := filepath.Dir(root)
		if err := os.Rename(stage, filepath.Join(temp, "moved")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(stage, 0o700); err != nil {
			t.Fatal(err)
		}
		sentinel = filepath.Join(stage, "unrelated")
		if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "changed before cleanup") {
		t.Fatalf("stage replacement status: %v", err)
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "keep" {
		t.Fatalf("unrelated directory was removed: %v", err)
	}
}
