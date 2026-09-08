package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// runtimeConfig describes the compatibility shell entrypoint environment. The
// dispatcher chooses Runtime before the selected backend reads EnvPath.
type runtimeConfig struct {
	Runtime      string
	EnvPath      string
	EnvExists    bool
	Values       map[string]string
	NativeBindir string
	Compose      []string
}

func resolveConfig(root string, options Options, inherited []string) (runtimeConfig, error) {
	values := make(map[string]string, len(inherited))
	for _, entry := range inherited {
		if name, value, ok := strings.Cut(entry, "="); ok {
			values[name] = value
		}
	}
	if err := validateShellStartup(values); err != nil {
		return runtimeConfig{}, err
	}
	if options.Runtime != "" {
		values["PGWORKBENCH_RUNTIME"] = options.Runtime
	}
	if options.NativeBindir != "" {
		values["PGWORKBENCH_NATIVE_BINDIR"] = options.NativeBindir
	}
	selectedRuntime := shellDefault(values["PGWORKBENCH_RUNTIME"], "docker")
	if selectedRuntime != "docker" && selectedRuntime != "native" {
		return runtimeConfig{}, fmt.Errorf("unsupported runtime; expected docker or native")
	}
	marker := shellDefault(values["PGWORKBENCH_EXACT_ENVIRONMENT"], "0")
	if marker != "0" && marker != "1" {
		return runtimeConfig{}, fmt.Errorf("PGWORKBENCH_EXACT_ENVIRONMENT must be 0 or 1")
	}
	values["PGWORKBENCH_EXACT_ENVIRONMENT"] = marker

	envPath := values["ENV_FILE"]
	if envPath == "" {
		envPath = filepath.Join(root, ".env")
		regular, err := regularEnvFile(envPath)
		if err != nil {
			return runtimeConfig{}, err
		}
		if !regular {
			envPath = filepath.Join(root, ".env.example")
		}
	} else if !filepath.IsAbs(envPath) {
		envPath = shellPathJoin(root, envPath)
	}
	regular, err := regularEnvFile(envPath)
	if err != nil {
		return runtimeConfig{}, err
	}
	if regular && marker != "1" {
		content, err := os.ReadFile(envPath)
		if err != nil {
			return runtimeConfig{}, fmt.Errorf("cannot read selected env file: %w", err)
		}
		before := copyConfigValues(values)
		if err := parseRuntimeEnv(content, values, root, envPath); err != nil {
			return runtimeConfig{}, err
		}
		for name, value := range before {
			if preservedRuntimeName(name, selectedRuntime) {
				values[name] = value
			}
		}
	}
	if selectedRuntime == "native" {
		// native_runtime.sh clears every libpq setting that could supplement
		// or override the owned loopback endpoint supplied to its clients.
		for _, name := range []string{
			"PGHOSTADDR", "PGSERVICE", "PGSERVICEFILE", "PGPASSFILE", "PGOPTIONS",
			"PGTARGETSESSIONATTRS", "PGSSLMODE", "PGSSLROOTCERT", "PGSSLCERT", "PGSSLKEY",
			"PGREQUIRESSL", "PGREQUIREAUTH", "PGCHANNELBINDING",
		} {
			delete(values, name)
		}
	}

	bindir := values["PGWORKBENCH_NATIVE_BINDIR"]
	if bindir == "" && values["PG_INSTALL_DIR"] != "" {
		bindir = shellPathJoin(values["PG_INSTALL_DIR"], "bin")
	}
	if bindir != "" && !filepath.IsAbs(bindir) {
		bindir = shellPathJoin(root, bindir)
	}
	composeText := shellDefault(values["COMPOSE"], "docker compose")
	// topology.sh uses read -r -a with the default IFS, and read consumes only
	// the first line. In particular, quotes are literal, not shell syntax.
	composeText, _, _ = strings.Cut(composeText, "\n")
	compose := strings.FieldsFunc(composeText, func(r rune) bool { return r == ' ' || r == '\t' })
	if selectedRuntime == "docker" && len(compose) == 0 {
		return runtimeConfig{}, fmt.Errorf("COMPOSE must contain a command")
	}
	return runtimeConfig{
		Runtime: selectedRuntime, EnvPath: envPath, EnvExists: regular,
		Values: values, NativeBindir: bindir, Compose: compose,
	}, nil
}

// Do not clean a user-selected path: symlink/.. resolves differently from
// filepath.Join's lexical removal of the preceding component.
func shellPathJoin(base, relative string) string {
	return base + string(filepath.Separator) + relative
}

func validateShellStartup(values map[string]string) error {
	for name, value := range values {
		if strings.HasPrefix(name, "BASH_FUNC_") {
			return fmt.Errorf("exported shell functions prevent declarative runtime resolution")
		}
		switch name {
		case "BASH_ENV", "ENV":
			// The exact-environment runner deliberately selects the empty
			// device. Every other nonempty startup source is uninspected code.
			if value != "" && value != "/dev/null" {
				return fmt.Errorf("shell startup files prevent declarative runtime resolution")
			}
		case "SHELLOPTS", "BASHOPTS", "BASH_COMPAT", "POSIXLY_CORRECT", "BASH_XTRACEFD":
			if value != "" {
				return fmt.Errorf("inherited shell options prevent declarative runtime resolution")
			}
		}
	}
	return nil
}

func regularEnvFile(path string) (bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cannot inspect selected env file: %w", err)
	}
	return info.Mode().IsRegular(), nil
}

func copyConfigValues(values map[string]string) map[string]string {
	copy := make(map[string]string, len(values))
	for key, value := range values {
		copy[key] = value
	}
	return copy
}

func shellDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func preservedRuntimeName(name, selectedRuntime string) bool {
	if name == "PGWORKBENCH_EXACT_ENVIRONMENT" {
		return true
	}
	if name == "ENV_FILE" || name == "TOPOLOGY" || strings.HasPrefix(name, "POSTGRES_") || strings.HasPrefix(name, "PGBOUNCER_") || strings.HasPrefix(name, "ALLOW_") {
		return true
	}
	if selectedRuntime == "native" {
		return name == "PG_INSTALL_DIR" || strings.HasPrefix(name, "PGWORKBENCH_")
	}
	return name == "COMPOSE" || name == "PGWORKBENCH_EXPERIMENT_MODE" || strings.HasPrefix(name, "TOPOLOGY_") || strings.HasPrefix(name, "WORKLOAD_PG") || strings.HasPrefix(name, "LOGICAL_REPLICATION_")
}

// parseRuntimeEnv deliberately accepts declarative assignments, not shell
// programs. It models assignment-word quoting and named parameter defaults;
// unsupported syntax fails closed even in a parameter branch that is unused.
// Errors contain a line number and fixed explanation, never assignment values.
func parseRuntimeEnv(content []byte, values map[string]string, root, envPath string) error {
	context := copyConfigValues(values)
	context["REPO_DIR"] = root
	context["ENV_PATH"] = envPath
	for index, line := range strings.Split(string(content), "\n") {
		fail := func(reason string) error { return fmt.Errorf("env file line %d: %s", index+1, reason) }
		if strings.ContainsAny(line, "\x00\r") {
			return fail("unsupported control character")
		}
		line = strings.TrimLeft(line, " \t")
		if line == "" || line[0] == '#' {
			continue
		}
		if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
			line = strings.TrimLeft(line[len("export"):], " \t")
		}
		nameEnd := 0
		for nameEnd < len(line) && isEnvNameByte(line[nameEnd], nameEnd == 0) {
			nameEnd++
		}
		if nameEnd == 0 || nameEnd == len(line) || line[nameEnd] != '=' {
			return fail("expected one NAME=value assignment")
		}
		name := line[:nameEnd]
		if reservedConfigName(name) {
			return fail("assignment to a shell or runtime control is unsupported")
		}
		parser := envWordParser{text: line[nameEnd+1:], values: context}
		value, err := parser.word(false, false, true)
		if err != nil {
			return fail(err.Error())
		}
		rest := strings.TrimLeft(parser.text[parser.pos:], " \t")
		if rest != "" && rest[0] != '#' {
			return fail("only one assignment and an optional comment are supported")
		}
		values[name] = value
		context[name] = value
	}
	return nil
}

func isEnvNameByte(ch byte, first bool) bool {
	return ch == '_' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || !first && ch >= '0' && ch <= '9'
}

func reservedConfigName(name string) bool {
	switch name {
	case "BASH", "SHLVL", "HOSTNAME", "HOSTTYPE", "OSTYPE", "MACHTYPE", "_", "HISTCMD", "COLUMNS", "LINES", "EPOCHSECONDS", "EPOCHREALTIME", "COMP_WORDBREAKS", "COMPREPLY", "OPTERR", "PS0", "PS1", "PS2", "PS3", "PS4", "SHELL", "TERM":
		return true
	case "PGWORKBENCH_EXACT_ENVIRONMENT", "REPO_DIR", "ENV_PATH", "PRESERVED_ENV_NAMES", "PRESERVED_ENV_VALUES", "COMPOSE_CMD", "COMPOSE_ARGS", "TOPOLOGY_NAME", "RUNTIME", "RUNTIME_ROOT", "DATA_DIR", "LOG_DIR", "LOG_FILE", "STATE_FILE", "WRITE_STATE_TEMP", "INITDB_BIN", "PG_CTL_BIN", "CREATEDB_BIN", "PG_ISREADY_BIN", "PSQL_BIN", "ACTION", "env_file", "IFS", "BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS", "BASH_COMPAT", "BASH_XTRACEFD", "CDPATH", "GLOBIGNORE", "POSIXLY_CORRECT", "BASH_ARGV0", "BASH_SUBSHELL", "BASHPID", "UID", "EUID", "PPID", "RANDOM", "SRANDOM", "SECONDS", "LINENO", "PWD", "OLDPWD", "DIRSTACK", "GROUPS", "FUNCNAME", "BASH_SOURCE", "BASH_LINENO", "BASH_VERSINFO", "PIPESTATUS", "OPTIND", "OPTARG":
		return true
	}
	return strings.HasPrefix(name, "BASH_") || strings.HasPrefix(name, "COMP_")
}

type envWordParser struct {
	text   string
	pos    int
	values map[string]string
}

// word reads a complete assignment word, or the default word inside ${...}.
// In a double-quoted expansion, unquoted fallback text inherits double-quote
// backslash behavior and treats single quote characters literally.
func (p *envWordParser) word(braced, doubleContext, evaluate bool) (string, error) {
	var value strings.Builder
	for p.pos < len(p.text) {
		ch := p.text[p.pos]
		if braced && ch == '}' {
			p.pos++
			return value.String(), nil
		}
		if !braced && (ch == ' ' || ch == '\t') {
			return value.String(), nil
		}
		p.pos++
		switch ch {
		case '\'':
			if doubleContext {
				value.WriteByte(ch)
				continue
			}
			end := strings.IndexByte(p.text[p.pos:], '\'')
			if end < 0 {
				return "", fmt.Errorf("unterminated single quote; multiline values are unsupported")
			}
			value.WriteString(p.text[p.pos : p.pos+end])
			p.pos += end + 1
		case '"':
			// Quotes inside an already double-quoted default word remove
			// their own delimiters but switch back to ordinary escapes.
			quoted, err := p.doubleQuoted(!doubleContext, evaluate)
			if err != nil {
				return "", err
			}
			value.WriteString(quoted)
		case '\\':
			// In ${...}, an escaped closing brace is not the delimiter;
			// modern Bash removes this escape even inside outer quotes.
			doubleEscape := doubleContext && !(braced && p.pos < len(p.text) && p.text[p.pos] == '}')
			escaped, err := p.escape(doubleEscape)
			if err != nil {
				return "", err
			}
			value.WriteString(escaped)
		case '$':
			if braced && p.pos < len(p.text) && (p.text[p.pos] == '\'' || p.text[p.pos] == '"') {
				return "", fmt.Errorf("dollar quoting in parameter defaults is unsupported")
			}
			expanded, err := p.parameter(doubleContext, evaluate)
			if err != nil {
				return "", err
			}
			value.WriteString(expanded)
		case '`':
			return "", fmt.Errorf("command substitution is unsupported")
		case ';', '|', '&', '<', '>', '(', ')':
			if !doubleContext {
				return "", fmt.Errorf("shell control syntax is unsupported")
			}
			value.WriteByte(ch)
		case '~':
			if !doubleContext {
				return "", fmt.Errorf("unquoted tilde syntax is unsupported")
			}
			value.WriteByte(ch)
		default:
			value.WriteByte(ch)
		}
	}
	if braced {
		return "", fmt.Errorf("unterminated parameter expansion")
	}
	return value.String(), nil
}

func (p *envWordParser) doubleQuoted(doubleEscape, evaluate bool) (string, error) {
	var value strings.Builder
	for p.pos < len(p.text) {
		ch := p.text[p.pos]
		p.pos++
		switch ch {
		case '"':
			return value.String(), nil
		case '\\':
			escaped, err := p.escape(doubleEscape)
			if err != nil {
				return "", err
			}
			value.WriteString(escaped)
		case '$':
			expanded, err := p.parameter(doubleEscape, evaluate)
			if err != nil {
				return "", err
			}
			value.WriteString(expanded)
		case '`':
			return "", fmt.Errorf("command substitution is unsupported")
		default:
			value.WriteByte(ch)
		}
	}
	return "", fmt.Errorf("unterminated double quote; multiline values are unsupported")
}

func (p *envWordParser) escape(doubleQuoted bool) (string, error) {
	if p.pos == len(p.text) {
		return "", fmt.Errorf("line continuation is unsupported")
	}
	ch := p.text[p.pos]
	p.pos++
	if doubleQuoted && ch != '$' && ch != '`' && ch != '"' && ch != '\\' {
		return "\\" + string(ch), nil
	}
	return string(ch), nil
}

func (p *envWordParser) parameter(doubleContext, evaluate bool) (string, error) {
	if p.pos == len(p.text) {
		return "$", nil
	}
	braced := p.text[p.pos] == '{'
	if braced {
		p.pos++
	}
	start := p.pos
	for p.pos < len(p.text) && isEnvNameByte(p.text[p.pos], p.pos == start) {
		p.pos++
	}
	if start == p.pos {
		if !braced && doubleContext && (p.text[p.pos] == '\'' || p.text[p.pos] == '"') {
			return "$", nil
		}
		if !braced && !strings.ContainsRune("([{$?!#-*@0123456789'\"", rune(p.text[p.pos])) {
			return "$", nil
		}
		return "", fmt.Errorf("only named parameter expansions are supported")
	}
	name := p.text[start:p.pos]
	if reservedConfigName(name) && name != "REPO_DIR" && name != "ENV_PATH" && name != "PGWORKBENCH_EXACT_ENVIRONMENT" {
		return "", fmt.Errorf("shell or runtime control expansion is unsupported")
	}
	value, present := p.values[name]
	if name == "PATH" && !present {
		// Bash initializes an absent PATH itself. Treating it as unset here
		// could select a default that the actual shell never selects.
		return "", fmt.Errorf("unset PATH expansion requires a shell-provided default")
	}
	if !braced {
		if !present && evaluate {
			return "", fmt.Errorf("parameter expansion references an unset variable")
		}
		return value, nil
	}
	if p.pos == len(p.text) {
		return "", fmt.Errorf("unterminated parameter expansion")
	}
	if p.text[p.pos] == '}' {
		p.pos++
		if !present && evaluate {
			return "", fmt.Errorf("parameter expansion references an unset variable")
		}
		return value, nil
	}
	useFallback := !present
	if strings.HasPrefix(p.text[p.pos:], ":-") {
		p.pos += 2
		useFallback = !present || value == ""
	} else if p.text[p.pos] == '-' {
		p.pos++
	} else {
		return "", fmt.Errorf("only parameter default operators are supported")
	}
	fallback, err := p.word(true, doubleContext, evaluate && useFallback)
	if err != nil {
		return "", err
	}
	if useFallback {
		return fallback, nil
	}
	return value, nil
}
