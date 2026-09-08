package doctor

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveConfigRuntimeAndOverridePrecedence(t *testing.T) {
	root := configRoot(t, "PGWORKBENCH_RUNTIME=native\nPOSTGRES_HOST=localhost\nPOSTGRES_DB=postgres\nCOMPOSE=file-compose\nCOMPOSE_FILE=file.yaml\nCOPY=$POSTGRES_HOST\n")
	config, err := resolveConfig(root, Options{}, []string{
		"POSTGRES_HOST=remote.example", "POSTGRES_DB=", "COMPOSE=wrapper compose", "COMPOSE_FILE=process.yaml",
	})
	if err != nil {
		t.Fatal(err)
	}
	if config.Runtime != "docker" || config.Values["PGWORKBENCH_RUNTIME"] != "native" {
		t.Fatalf("dispatcher runtime must precede sourcing: %#v", config)
	}
	if config.Values["POSTGRES_HOST"] != "remote.example" || config.Values["POSTGRES_DB"] != "" || config.Values["COPY"] != "localhost" {
		t.Fatalf("source-time expansion and post-source restoration differ: %#v", config.Values)
	}
	if config.Values["COMPOSE_FILE"] != "file.yaml" || !reflect.DeepEqual(config.Compose, []string{"wrapper", "compose"}) {
		t.Fatalf("wrong Compose precedence: %#v", config)
	}
	config, err = resolveConfig(root, Options{Runtime: "native"}, []string{"PGWORKBENCH_RUNTIME=docker"})
	if err != nil || config.Runtime != "native" || config.Values["PGWORKBENCH_RUNTIME"] != "native" {
		t.Fatalf("explicit runtime override was lost: %#v, %v", config, err)
	}
}

func TestResolveConfigNativeBinaryLookup(t *testing.T) {
	for _, tc := range []struct {
		name      string
		file      string
		inherited []string
		explicit  string
		want      string
	}{
		{name: "file bindir", file: "PGWORKBENCH_NATIVE_BINDIR=toolchain/bin\n", want: "toolchain/bin"},
		{name: "install fallback", file: "PG_INSTALL_DIR=source/install\n", want: "source/install/bin"},
		{name: "bindir override", file: "PGWORKBENCH_NATIVE_BINDIR=wrong\n", inherited: []string{"PGWORKBENCH_NATIVE_BINDIR=override"}, want: "override"},
		{name: "empty bindir uses install", file: "PGWORKBENCH_NATIVE_BINDIR=wrong\nPG_INSTALL_DIR=installation\n", inherited: []string{"PGWORKBENCH_NATIVE_BINDIR="}, want: "installation/bin"},
		{name: "empty install uses PATH", file: "PG_INSTALL_DIR=wrong\n", inherited: []string{"PG_INSTALL_DIR="}},
		{name: "explicit bindir", file: "PGWORKBENCH_NATIVE_BINDIR=wrong\n", inherited: []string{"PGWORKBENCH_NATIVE_BINDIR=also-wrong"}, explicit: "explicit/bin", want: "explicit/bin"},
		{name: "absolute", file: "PG_INSTALL_DIR=/opt/postgres\n", want: "/opt/postgres/bin"},
		{name: "whitespace is a path", file: "PGWORKBENCH_NATIVE_BINDIR=' '\n", want: " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := configRoot(t, tc.file)
			config, err := resolveConfig(root, Options{Runtime: "native", NativeBindir: tc.explicit}, tc.inherited)
			if err != nil {
				t.Fatal(err)
			}
			want := tc.want
			if want != "" && !filepath.IsAbs(want) {
				want = filepath.Join(root, want)
			}
			if config.NativeBindir != want {
				t.Fatalf("bindir=%q, want %q", config.NativeBindir, want)
			}
		})
	}
}

func TestResolveConfigEnvFileSelection(t *testing.T) {
	root := configRoot(t, "SELECTED=example\n")
	writeConfigFile(t, filepath.Join(root, ".env"), "SELECTED=default\n")
	writeConfigFile(t, filepath.Join(root, "selected.env"), "SELECTED=selected\n")
	for _, tc := range []struct {
		name     string
		value    string
		selected string
		path     string
	}{
		{name: "empty uses default", selected: "default", path: filepath.Join(root, ".env")},
		{name: "root relative", value: "selected.env", selected: "selected", path: filepath.Join(root, "selected.env")},
		{name: "absolute", value: filepath.Join(root, "selected.env"), selected: "selected", path: filepath.Join(root, "selected.env")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := resolveConfig(root, Options{}, []string{"ENV_FILE=" + tc.value})
			if err != nil || !config.EnvExists || config.EnvPath != tc.path || config.Values["SELECTED"] != tc.selected {
				t.Fatalf("selected config=%#v, error=%v", config, err)
			}
		})
	}
	config, err := resolveConfig(root, Options{}, []string{"ENV_FILE=missing.env"})
	if err != nil || config.EnvExists || config.Values["SELECTED"] != "" {
		t.Fatalf("explicit missing path must not load a different file: %#v, %v", config, err)
	}
	config, err = resolveConfig(root, Options{}, []string{"ENV_FILE=" + root})
	if err != nil || config.EnvExists {
		t.Fatalf("nonregular explicit path must not be sourced: %#v, %v", config, err)
	}
}

func TestResolveConfigNonregularDefaultFallsBack(t *testing.T) {
	root := configRoot(t, "SELECTED=example\n")
	if err := os.Mkdir(filepath.Join(root, ".env"), 0o700); err != nil {
		t.Fatal(err)
	}
	config, err := resolveConfig(root, Options{}, nil)
	if err != nil || config.Values["SELECTED"] != "example" {
		t.Fatalf("directory .env should fall back to example: %#v, %v", config, err)
	}
}

func TestResolveConfigPreservesSymlinkParentTraversal(t *testing.T) {
	root := configRoot(t, "SELECTED=example\n")
	if err := os.MkdirAll(filepath.Join(root, "nested", "place"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "nested", "place"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	writeConfigFile(t, filepath.Join(root, "selected.env"), "SELECTED=wrong\n")
	writeConfigFile(t, filepath.Join(root, "nested", "selected.env"), "SELECTED=correct\nPG_INSTALL_DIR=link/..\n")
	config, err := resolveConfig(root, Options{Runtime: "native"}, []string{"ENV_FILE=link/../selected.env"})
	if err != nil {
		t.Fatal(err)
	}
	if config.Values["SELECTED"] != "correct" || config.EnvPath != root+"/link/../selected.env" || config.NativeBindir != root+"/link/../bin" {
		t.Fatalf("symlink parent traversal was lexically rewritten: %#v", config)
	}
	config, err = resolveConfig(root, Options{Runtime: "native", NativeBindir: "link/../bin"}, nil)
	if err != nil || config.NativeBindir != root+"/link/../bin" {
		t.Fatalf("explicit bindir traversal was rewritten: %#v, %v", config, err)
	}
}

func TestResolveConfigRejectsUnreadableSelectedFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read files without permission bits")
	}
	root := configRoot(t, "POSTGRES_HOST=localhost\n")
	if err := os.Chmod(filepath.Join(root, ".env.example"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveConfig(root, Options{}, nil); err == nil {
		t.Fatal("unreadable selected file was accepted")
	}
}

func TestResolveConfigExactEnvironmentBoundary(t *testing.T) {
	root := configRoot(t, "POSTGRES_HOST=from-file\nPGWORKBENCH_EXACT_ENVIRONMENT=1\n")
	for _, value := range []string{"0", ""} {
		if _, err := resolveConfig(root, Options{}, []string{"PGWORKBENCH_EXACT_ENVIRONMENT=" + value}); err == nil || !strings.Contains(err.Error(), "line 2") {
			t.Fatalf("readonly marker assignment accepted: %v", err)
		}
	}
	config, err := resolveConfig(root, Options{}, []string{"PGWORKBENCH_EXACT_ENVIRONMENT=1", "POSTGRES_HOST=from-process"})
	if err != nil || config.Values["POSTGRES_HOST"] != "from-process" {
		t.Fatalf("exact mode sourced file: %#v, %v", config, err)
	}
	for _, value := range []string{" 1", "2", "TRUE"} {
		if _, err := resolveConfig(root, Options{}, []string{"PGWORKBENCH_EXACT_ENVIRONMENT=" + value}); err == nil {
			t.Fatalf("invalid exact marker %q accepted", value)
		}
	}
}

func TestResolveConfigRuntimeDoesNotTrim(t *testing.T) {
	root := configRoot(t, "PGWORKBENCH_RUNTIME=native\n")
	for _, value := range []string{" native", "native ", "NATIVE", "unsupported"} {
		if _, err := resolveConfig(root, Options{}, []string{"PGWORKBENCH_RUNTIME=" + value}); err == nil {
			t.Fatalf("invalid runtime %q accepted", value)
		}
	}
	config, err := resolveConfig(root, Options{}, []string{"PGWORKBENCH_RUNTIME="})
	if err != nil || config.Runtime != "docker" {
		t.Fatalf("empty runtime did not default: %#v, %v", config, err)
	}
}

func TestResolveConfigRejectsUninspectedShellStartup(t *testing.T) {
	root := configRoot(t, "POSTGRES_HOST=localhost\n")
	secret := "private-do-not-print-this"
	for _, name := range []string{"BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS", "BASH_COMPAT", "POSIXLY_CORRECT", "BASH_XTRACEFD", "BASH_FUNC_example%%"} {
		t.Run(name, func(t *testing.T) {
			_, err := resolveConfig(root, Options{}, []string{name + "=" + secret})
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Fatalf("expected value-free startup failure, got %v", err)
			}
		})
	}
	if _, err := resolveConfig(root, Options{}, []string{"BASH_ENV=/dev/null", "ENV="}); err != nil {
		t.Fatalf("inert startup source was rejected: %v", err)
	}
}

func TestResolveConfigSanitizesNativeLibpqRoutes(t *testing.T) {
	root := configRoot(t, "PGHOSTADDR=from-file\nPGSERVICEFILE=from-file\nPGOPTIONS=from-file\n")
	keys := []string{"PGHOSTADDR", "PGSERVICE", "PGSERVICEFILE", "PGPASSFILE", "PGOPTIONS", "PGTARGETSESSIONATTRS", "PGSSLMODE", "PGSSLROOTCERT", "PGSSLCERT", "PGSSLKEY", "PGREQUIRESSL", "PGREQUIREAUTH", "PGCHANNELBINDING"}
	inherited := make([]string, 0, len(keys))
	for _, key := range keys {
		inherited = append(inherited, key+"=from-process")
	}
	config, err := resolveConfig(root, Options{Runtime: "native"}, inherited)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if _, present := config.Values[key]; present {
			t.Errorf("native runtime did not remove %s", key)
		}
	}
	config, err = resolveConfig(root, Options{Runtime: "docker"}, inherited)
	if err != nil || config.Values["PGHOSTADDR"] != "from-file" {
		t.Fatalf("compatibility Docker environment was incorrectly sanitized: %#v, %v", config, err)
	}
}

func TestResolveConfigComposeReadSemantics(t *testing.T) {
	root := configRoot(t, "")
	for _, tc := range []struct {
		input string
		want  []string
	}{
		{input: "", want: []string{"docker", "compose"}},
		{input: " \tdocker  compose --project-name test  ", want: []string{"docker", "compose", "--project-name", "test"}},
		{input: "docker compose\nignored second line", want: []string{"docker", "compose"}},
		{input: "wrapper 'literal words'", want: []string{"wrapper", "'literal", "words'"}},
		{input: "docker\u00a0compose", want: []string{"docker\u00a0compose"}},
	} {
		config, err := resolveConfig(root, Options{}, []string{"COMPOSE=" + tc.input})
		if err != nil || !reflect.DeepEqual(config.Compose, tc.want) {
			t.Fatalf("input %q: compose=%#v, want %#v, err=%v", tc.input, config.Compose, tc.want, err)
		}
	}
	if _, err := resolveConfig(root, Options{}, []string{"COMPOSE= \t"}); err == nil {
		t.Fatal("whitespace-only command was accepted")
	}
}

func TestParseRuntimeEnvMatchesBashAssignments(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("Bash is unavailable for independent assignment oracle")
	}
	// These are static declarative test inputs, never user configuration. The
	// malicious-input tests below are intentionally never sent to a shell.
	for _, source := range []string{
		"A=plain\nB=\nC=$A\n",
		"  # comment\nexport A='single $literal `literal`'\nB=\"double space\" # comment\n",
		"A=unquoted\\ space\nB=prefix' single'\" double\"tail\nC=literal#hash\nD= # comment\n",
		"A=\"one\\ntwo\\tthree\\qfour\"\nB=\"escaped \\\" \\\\ \\$ \\`\"\n",
		"A=${MISSING:-fallback}\nB=${MISSING-${A}-suffix}\nC=${A:-$MISSING}\nD=${MISSING:-${ALSO_MISSING:-nested}}\n",
		"A=\nB=${A-fallback}\nC=${A:-fallback}\nD=${A}\nE=$A\n",
		"A=${MISSING:-hello world}\nB=${MISSING:-'quoted value'}\nC=${MISSING:-\"}\"}\n",
		"A=\"${MISSING:-a\\ b}\"\nB=\"${MISSING:-\\q}\"\nC=\"${MISSING:-'a'}\"\nD=\"${MISSING:-\"a b\"}\"\n",
		"A=\"${MISSING:-\"a\\ b\"}\"\nB=\"${MISSING:-\"\\q\"}\"\nC=\"${MISSING:-\"'a'\"}\"\nD=\"${MISSING:-a\\}b}\"\nE=${MISSING:-a\\}b}\n",
		"A='$(not executed)'\nB=\\$\\(literal\\)\nC=\"\\$(literal)\"\nD='$VALUE'\nE=$D\n",
		"A=$\nB=\"$\"\nC=$%\nD=\\~\nE='~'\n",
		"A=\"$'literal'\"\nB=\"$'a\\nb'\"\n",
	} {
		t.Run(source, func(t *testing.T) {
			values := map[string]string{}
			if err := parseRuntimeEnv([]byte(source), values, "/workspace", "/workspace/.env"); err != nil {
				t.Fatal(err)
			}
			command := exec.Command(bash, "--noprofile", "--norc", "-eu", "-c", source+"\nprintf '%s\\0' \"${A-}\" \"${B-}\" \"${C-}\" \"${D-}\" \"${E-}\"")
			command.Env = []string{"PATH=/usr/bin:/bin", "BASH_ENV=/dev/null"}
			output, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("static Bash oracle failed: %s: %v", output, err)
			}
			want := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
			for index, key := range []string{"A", "B", "C", "D", "E"} {
				if values[key] != want[index] {
					t.Errorf("%s=%q, Bash returned %q", key, values[key], want[index])
				}
			}
		})
	}
}

func TestParseRuntimeEnvRejectsUnsupportedOrUnboundSyntax(t *testing.T) {
	for _, source := range []string{
		"A=$MISSING", "A=${MISSING}", "A=${MISSING:-$ALSO_MISSING}", "A=${MISSING:=value}",
		"A=${MISSING:+value}", "A=${#MISSING}", "A=${MISSING:1}", "A=$?", "A=$$", "A=$1", "A=$'quoted'",
		"A=~", "A=hello; true", "A=value B=other", "A=\"unterminated", "A='unterminated", "A=continued\\",
		"A=$(command)", "A=$((1+1))", "A=$[1+1]", "A=`command`", "A=<(command)", "A=\"$(command)\"",
		"A=present\nB=${A:-$(command)}", "A=present\nB=${A:-`command`}",
		"A=1\r", "A=one\x00two", "NAME =value", "export NAME", "REPO_DIR=elsewhere", "IFS=:",
		"PATH=/tmp\nPGWORKBENCH_EXACT_ENVIRONMENT=0", "A=$RANDOM", "A=${PWD:-elsewhere}",
		"A=\"${MISSING:-$'a\\nb'}\"", "A=\"${MISSING:-$\"hello\"}\"", "A=\"${MISSING:-${ALSO:-$'x'}}\"",
		"A=present\nB=\"${A:-$'unused'}\"",
	} {
		t.Run(source, func(t *testing.T) {
			if err := parseRuntimeEnv([]byte(source), map[string]string{}, "/workspace", "/workspace/.env"); err == nil {
				t.Fatal("unsupported input accepted")
			}
		})
	}
}

func TestParseRuntimeEnvRejectsShellCreatedVariableFallbacks(t *testing.T) {
	for _, name := range []string{
		"BASH", "BASH_VERSION", "BASH_COMMAND", "BASH_EXECUTION_STRING", "BASH_MONOSECONDS",
		"SHLVL", "HOSTNAME", "HOSTTYPE", "OSTYPE", "MACHTYPE", "_", "HISTCMD", "COLUMNS", "LINES",
		"EPOCHREALTIME", "EPOCHSECONDS", "COMP_WORDBREAKS", "OPTERR", "PS1", "PS2", "PS3", "PS4", "SHELL", "TERM",
	} {
		t.Run(name, func(t *testing.T) {
			for _, inherited := range []map[string]string{{}, {name: "inherited"}} {
				for _, input := range []string{"POSTGRES_HOST=${" + name + ":-127.0.0.1}", name + "=127.0.0.1"} {
					if err := parseRuntimeEnv([]byte(input), copyConfigValues(inherited), "/workspace", "/workspace/.env"); err == nil {
						t.Fatalf("shell-created variable was treated as ordinary configuration: %s", input)
					}
				}
			}
		})
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("Bash is unavailable for independent special-variable oracle")
	}
	command := exec.Command(bash, "--noprofile", "--norc", "-eu", "-c", "POSTGRES_HOST=${BASH_VERSION:-127.0.0.1}; printf '%s' \"$POSTGRES_HOST\"")
	command.Env = []string{"PATH=/usr/bin:/bin", "BASH_ENV=/dev/null"}
	output, err := command.CombinedOutput()
	if err != nil || string(output) == "127.0.0.1" || len(output) == 0 {
		t.Fatalf("Bash special-variable oracle did not demonstrate nonfallback behavior: %q, %v", output, err)
	}
}

func TestParseRuntimeEnvDoesNotInventAbsentPathDefaults(t *testing.T) {
	for _, input := range []string{
		"POSTGRES_HOST=${PATH:-127.0.0.1}",
		"POSTGRES_HOST=${PATH:-127.0.0.1}\nPATH=/usr/bin:/bin",
		"POSTGRES_HOST=${PATH-127.0.0.1}",
	} {
		if err := parseRuntimeEnv([]byte(input), map[string]string{}, "/workspace", "/workspace/.env"); err == nil {
			t.Fatal("absent shell-defaulted PATH was treated as unset")
		}
	}
	for _, tc := range []struct {
		input     string
		inherited map[string]string
		want      string
	}{
		{input: "POSTGRES_HOST=${PATH:-127.0.0.1}", inherited: map[string]string{"PATH": ""}, want: "127.0.0.1"},
		{input: "POSTGRES_HOST=${PATH:-127.0.0.1}", inherited: map[string]string{"PATH": "inherited"}, want: "inherited"},
		{input: "PATH=literal\nPOSTGRES_HOST=${PATH:-127.0.0.1}", inherited: map[string]string{}, want: "literal"},
	} {
		if err := parseRuntimeEnv([]byte(tc.input), tc.inherited, "/workspace", "/workspace/.env"); err != nil || tc.inherited["POSTGRES_HOST"] != tc.want {
			t.Fatalf("explicit PATH was not respected: %#v, %v", tc.inherited, err)
		}
	}
}

func TestResolveConfigNeverExecutesOrDisclosesEnvValues(t *testing.T) {
	root := configRoot(t, "")
	marker := filepath.Join(root, "executed")
	secret := "private-do-not-print-this"
	for _, assignment := range []string{
		"POSTGRES_PASSWORD=" + secret + "$(touch '" + marker + "')",
		"POSTGRES_PASSWORD=" + secret + "; touch '" + marker + "'",
		"POSTGRES_PASSWORD=" + secret + "`touch '" + marker + "'`",
		"POSTGRES_PASSWORD=" + secret + "\nPOSTGRES_HOST=${MISSING}",
	} {
		writeConfigFile(t, filepath.Join(root, ".env.example"), "# first line\n"+assignment+"\n")
		_, err := resolveConfig(root, Options{}, nil)
		if err == nil || !strings.Contains(err.Error(), "env file line ") || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), marker) {
			t.Fatalf("expected value-free line-number error, got %v", err)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("configuration was executed: %v", err)
		}
	}
}

func TestParseRuntimeEnvSupportsRepositoryExample(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", ".env.example"))
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	if err := parseRuntimeEnv(content, values, "/workspace", "/workspace/.env.example"); err != nil {
		t.Fatal(err)
	}
	if values["POSTGRES_HOST"] != "127.0.0.1" || values["PGWORKBENCH_RUNTIME"] != "docker" {
		t.Fatal("repository example values were not resolved")
	}
}

func TestParseRuntimeEnvRootExpansions(t *testing.T) {
	values := map[string]string{"REPO_DIR": "/hostile", "ENV_PATH": "/hostile.env", "PGWORKBENCH_EXACT_ENVIRONMENT": "0"}
	if err := parseRuntimeEnv([]byte("PG_INSTALL_DIR=$REPO_DIR/install\nSELECTED=${ENV_PATH}\nEXACT=$PGWORKBENCH_EXACT_ENVIRONMENT\n"), values, "/workspace", "/workspace/.env"); err != nil {
		t.Fatal(err)
	}
	if values["PG_INSTALL_DIR"] != "/workspace/install" || values["SELECTED"] != "/workspace/.env" || values["EXACT"] != "0" {
		t.Fatalf("runtime-owned expansion context was not applied: %#v", values)
	}
}

func configRoot(t *testing.T, example string) string {
	t.Helper()
	root := t.TempDir()
	writeConfigFile(t, filepath.Join(root, ".env.example"), example)
	return root
}

func writeConfigFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
