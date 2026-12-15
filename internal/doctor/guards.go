package doctor

import "strconv"

// checkLocalTarget mirrors the target guards used by the selected runtime. The
// shell defaults apply to unset and empty values, but do not trim other values.
func checkLocalTarget(result *Result, values map[string]string, runtime string) {
	host := value(values, "POSTGRES_HOST", "127.0.0.1")
	db := value(values, "POSTGRES_DB", "pg_experiment_workbench")
	allowNonlocal := value(values, "ALLOW_NONLOCAL_PG", "0")
	allowSystemDB := value(values, "ALLOW_SYSTEM_DB", "0")
	experimentMode := value(values, "PGWORKBENCH_EXPERIMENT_MODE", "0")

	if runtime == "native" {
		checkNativeTargetFields(result, values)
	}
	if experimentMode != "0" && experimentMode != "1" {
		add(result, Fail, "experiment mode guard", "PGWORKBENCH_EXPERIMENT_MODE must be 0 or 1")
		return
	}

	switch {
	case runtime == "native" && host != "127.0.0.1" && host != "localhost":
		add(result, Fail, "local target guard", "native runtime requires POSTGRES_HOST=127.0.0.1 or localhost")
	case experimentMode == "1":
		checkExperimentHosts(result, values, allowNonlocal)
	case allowNonlocal == "1":
		add(result, Warn, "local target guard", "ALLOW_NONLOCAL_PG=1")
	case !isLocalHost(host):
		add(result, Fail, "local target guard", "POSTGRES_HOST="+host)
	default:
		add(result, Pass, "local target guard", "POSTGRES_HOST="+host)
	}

	switch {
	case experimentMode == "1" && allowSystemDB != "0":
		add(result, Fail, "system db guard", "experiment runs require ALLOW_SYSTEM_DB=0")
	case experimentMode != "1" && allowSystemDB == "1":
		add(result, Warn, "system db guard", "ALLOW_SYSTEM_DB=1")
	case db == "postgres" || db == "template0" || db == "template1":
		add(result, Fail, "system db guard", "POSTGRES_DB="+db)
	default:
		add(result, Pass, "system db guard", "POSTGRES_DB="+db)
	}
}

func checkExperimentHosts(result *Result, values map[string]string, allowNonlocal string) {
	if allowNonlocal != "0" {
		add(result, Fail, "local target guard", "experiment runs require ALLOW_NONLOCAL_PG=0")
		return
	}
	for _, name := range []string{
		"POSTGRES_HOST",
		"POSTGRES_REPLICA_HOST",
		"POSTGRES_LOGICAL_SUBSCRIBER_HOST",
		"POSTGRES_UPGRADE_OLD_HOST",
		"POSTGRES_UPGRADE_NEW_HOST",
		"PGBOUNCER_HOST",
	} {
		host := value(values, name, "127.0.0.1")
		if !isLoopbackHost(host) {
			add(result, Fail, "local target guard", "experiment runs require loopback "+name+"; got "+host)
			return
		}
	}
	add(result, Pass, "local target guard", "experiment targets are loopback; ALLOW_NONLOCAL_PG=0")
}

func checkNativeTargetFields(result *Result, values map[string]string) {
	port := value(values, "POSTGRES_PORT", "55433")
	// Enforce the documented range without Bash's integer-wraparound behavior
	// for oversized inputs. Leading zeroes still represent decimal digits.
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber < 1024 {
		add(result, Fail, "native port guard", "POSTGRES_PORT must be decimal digits between 1024 and 65535")
	} else {
		add(result, Pass, "native port guard", "POSTGRES_PORT="+port)
	}
	for _, field := range []struct {
		key      string
		fallback string
		check    string
	}{
		{"POSTGRES_USER", "postgres", "native user guard"},
		{"POSTGRES_DB", "pg_experiment_workbench", "native database guard"},
	} {
		identifier := value(values, field.key, field.fallback)
		if !isSimpleIdentifier(identifier) {
			add(result, Fail, field.check, field.key+" must be a simple PostgreSQL identifier")
		} else {
			add(result, Pass, field.check, field.key+"="+identifier)
		}
	}
}

func isSimpleIdentifier(identifier string) bool {
	for i := 0; i < len(identifier); i++ {
		char := identifier[i]
		if char == '_' || char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || i > 0 && char >= '0' && char <= '9' {
			continue
		}
		return false
	}
	return identifier != ""
}

func value(values map[string]string, key string, fallback string) string {
	if value := values[key]; value != "" {
		return value
	}
	return fallback
}

func isLocalHost(host string) bool {
	return host == "postgres" || isLoopbackHost(host)
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}
