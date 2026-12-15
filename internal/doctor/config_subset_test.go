package doctor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRuntimeEnvSubsetMatchesStaticBashCorpus(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("Bash is unavailable for the independent static assignment oracle")
	}
	// This corpus is constructed only from the literals below, never from a
	// user's environment or configuration. Values containing shell syntax are
	// quoted data; the oracle executes only assignments and builtin printf.
	states := []struct {
		name  string
		set   bool
		value string
	}{
		{name: "unset"},
		{name: "empty", set: true},
		{name: "plain", set: true, value: "postgres"},
		{name: "delimiters", set: true, value: "a}b'c\"d\\e"},
		{name: "literal shell characters", set: true, value: "space $ ` ; | & < > ( ) ~ # * ? [ ]"},
	}
	expressions := []string{
		"${A:-fallback}", "${A-fallback}", "${A:-}", "${A-}",
		"${A:-${B:-fallback}}", "${A-${B-fallback}}",
		"${A:-${B-fallback}}", "${A-${B:-fallback}}",
		"${A:-before${B:-fallback}after}",
		"${A:-${B:-${ABSENT:-deep}}}",
		"${A:-$BOUND}", "${A-${BOUND}}", "$BOUND", "${BOUND}",
		"${A:-space # literal}", "${A:-literal{brace}",
	}
	wrappers := []func(string) string{
		func(expression string) string { return expression },
		func(expression string) string { return "\"" + expression + "\"" },
		func(expression string) string { return "'prefix '\"" + expression + "\"\\ suffix" },
	}
	type fixture struct {
		name   string
		source string
		value  string
	}
	var fixtures []fixture
	var script strings.Builder
	for _, a := range states {
		for _, b := range states {
			prefix := "BOUND=constant\n"
			for _, binding := range []struct {
				name  string
				set   bool
				value string
			}{{"A", a.set, a.value}, {"B", b.set, b.value}} {
				if binding.set {
					// POSIX single-quote concatenation, independent of the parser.
					prefix += binding.name + "='" + strings.ReplaceAll(binding.value, "'", "'\"'\"'") + "'\n"
				}
			}
			for expressionIndex, expression := range expressions {
				for wrapperIndex, wrap := range wrappers {
					source := prefix + "RESULT=" + wrap(expression) + "\n"
					values := map[string]string{}
					if err := parseRuntimeEnv([]byte(source), values, "/fixture", "/fixture/.env"); err != nil {
						t.Fatalf("accepted static source rejected: %q: %v", source, err)
					}
					fixtures = append(fixtures, fixture{
						name:   fmt.Sprintf("A=%s/B=%s/expression=%d/wrapper=%d", a.name, b.name, expressionIndex, wrapperIndex),
						source: source, value: values["RESULT"],
					})
					// Isolated subshells ensure an unset variable stays unset for
					// each fixture, regardless of earlier assignments.
					script.WriteString("(\n" + source + "printf '%s\\0' \"$RESULT\"\n)\n")
				}
			}
		}
	}
	command := exec.Command(bash, "--noprofile", "--norc", "-eu")
	command.Env = []string{"PATH=/usr/bin:/bin", "BASH_ENV=/dev/null"}
	command.Stdin = strings.NewReader(script.String())
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("static Bash corpus failed: %s: %v", output, err)
	}
	results := bytes.Split(output, []byte{0})
	if len(results) != len(fixtures)+1 || len(results[len(results)-1]) != 0 {
		t.Fatalf("Bash returned %d fields for %d fixtures", len(results), len(fixtures))
	}
	for index, fixture := range fixtures {
		if fixture.value != string(results[index]) {
			t.Errorf("%s: source %q: parser=%q, Bash=%q", fixture.name, fixture.source, fixture.value, results[index])
		}
	}
	t.Logf("compared %d independent Bash assignment results", len(fixtures))
}

func TestParseRuntimeEnvRejectsDefaultQuoteAndEscapeGrammar(t *testing.T) {
	// Reject these lexically even when the fallback is not evaluated. No input
	// in this rejection corpus is ever executed by a shell.
	words := []string{
		"'literal'", "\"literal\"", "a\\ b", "a\\}b", "\\q", "\\$BOUND",
		"'a}b'", "\"a}b\"", "${B:-'nested'}", "${B-\"nested\"}",
		"${B:-a\\}b}", "${B-${ABSENT:-'deep'}}",
	}
	count := 0
	for _, prefix := range []string{"", "A=\nB=\n", "A=postgres\nB=present\n"} {
		for _, operator := range []string{"-", ":-"} {
			for _, word := range words {
				for _, outerQuote := range []string{"", "\""} {
					source := prefix + "RESULT=" + outerQuote + "${A" + operator + word + "}" + outerQuote + "\n"
					if err := parseRuntimeEnv([]byte(source), map[string]string{}, "/fixture", "/fixture/.env"); err == nil {
						t.Errorf("unsupported fallback accepted: %q", source)
					}
					count++
				}
			}
		}
	}
	t.Logf("checked %d rejected default-word combinations", count)
}

func TestParseRuntimeEnvRejectsMalformedExpansions(t *testing.T) {
	for _, expression := range []string{
		"${", "${}", "${A", "${A:", "${A:-", "${A-", "${A:-x",
		"${A:-${", "${A:-${B}", "${A:-${B:-}", "${A:-${B:-x}",
		"${A:-${B:-${C:-x}}", "${A:-$'", "${A:-\"", "${A:-\\",
	} {
		for _, prefix := range []string{"", "A=present\nB=present\nC=present\n"} {
			for _, outerQuote := range []string{"", "\""} {
				source := prefix + "RESULT=" + outerQuote + expression + outerQuote + "\n"
				if err := parseRuntimeEnv([]byte(source), map[string]string{}, "/fixture", "/fixture/.env"); err == nil {
					t.Errorf("malformed expansion accepted: %q", source)
				}
			}
		}
	}
}

func TestDoctorRejectsComplexDefaultBeforeProbesAndWithoutValues(t *testing.T) {
	const secret = "private-config-value-must-not-appear"
	for _, runtime := range []string{"docker", "native"} {
		for _, word := range []string{"'" + secret + "}b'", "\"" + secret + "}b\"", secret + "\\}b", "${B:-'" + secret + "'}"} {
			t.Run(runtime+"/"+word, func(t *testing.T) {
				root := testRoot(t, "A=postgres\nPOSTGRES_PASSWORD="+secret+"\nPOSTGRES_DB=\"${A:-"+word+"}\"\n")
				lookups, commands, stats := 0, 0, 0
				result := Run(root, Options{Runtime: runtime}, Deps{
					LookupPath: func(string) (string, error) {
						lookups++
						return "/fixture/bin/unused", nil
					},
					RunCommand: func(Command) (string, error) {
						commands++
						return "GNU bash, version 5.3.3(1)-release", nil
					},
					Stat: func(path string) (os.FileInfo, error) {
						stats++
						return os.Stat(path)
					},
					Environ: func() []string { return []string{"PATH=/fixture/bin"} },
				})
				if result.Valid() || len(result.Checks) != 1 || result.Checks[0].Name != "runtime configuration" || result.Checks[0].Status != Fail {
					t.Fatalf("expected only configuration failure, got %#v", result)
				}
				if lookups != 0 || commands != 0 || stats != 0 {
					t.Fatalf("unsupported configuration reached prerequisite probes: lookups=%d commands=%d stats=%d", lookups, commands, stats)
				}
				if !strings.Contains(result.Checks[0].Detail, "line 3") {
					t.Fatalf("configuration failure lost source line: %#v", result)
				}
				var rendered bytes.Buffer
				if err := Render(&rendered, result); err != nil {
					t.Fatal(err)
				}
				encoded, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(rendered.String(), secret) || bytes.Contains(encoded, []byte(secret)) {
					t.Fatal("configuration failure disclosed an assignment value")
				}
			})
		}
	}
}

func TestComplexDefaultStaticBashFixtureRetainsRuntimeSystemDBGuard(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("Bash is unavailable for the independent runtime-guard oracle")
	}
	guard, err := filepath.Abs(filepath.Join("..", "..", "scripts", "guard_local_pg.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// Only this fixed assignment fixture is sourced. The existing guard exits
	// before any database command; no runtime lifecycle or user config is used.
	const source = "A=postgres\nPOSTGRES_DB=\"${A:-'a}b'}\"\nprintf 'resolved=%s\\n' \"$POSTGRES_DB\"\n. \"$1\"\n"
	command := exec.Command(bash, "--noprofile", "--norc", "-eu", "-c", source, "static-guard-fixture", guard)
	command.Env = []string{"PATH=/usr/bin:/bin", "BASH_ENV=/dev/null"}
	output, err := command.CombinedOutput()
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || exitError.ExitCode() != 2 {
		t.Fatalf("runtime guard did not reject with exit 2: %q: %v", output, err)
	}
	if !bytes.HasPrefix(output, []byte("resolved=postgres\n")) || !bytes.Contains(output, []byte("Refusing to target system database: postgres")) {
		t.Fatalf("Bash or runtime guard semantics changed: %q", output)
	}
}
