package doctor

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestTargetGuards(t *testing.T) {
	for _, test := range targetGuardCases() {
		t.Run(test.name, func(t *testing.T) {
			var result Result
			checkLocalTarget(&result, test.values, "docker")
			if result.Valid() != test.valid {
				t.Fatalf("valid=%v, want %v: %#v", result.Valid(), test.valid, result.Checks)
			}
		})
	}
}

func TestTargetGuardsMatchRuntimeScript(t *testing.T) {
	root := guardTestRoot(t)
	for _, test := range targetGuardCases() {
		t.Run(test.name, func(t *testing.T) {
			var result Result
			checkLocalTarget(&result, test.values, "docker")
			cmd := exec.Command("bash", filepath.Join(root, "scripts", "guard_local_pg.sh"))
			cmd.Env = guardTestEnv(test.values)
			output, err := cmd.CombinedOutput()
			if result.Valid() != (err == nil) {
				t.Fatalf("doctor valid=%v, runtime err=%v, output=%q; checks=%#v", result.Valid(), err, output, result.Checks)
			}
		})
	}
}

func TestNativeTargetGuards(t *testing.T) {
	for _, test := range nativeGuardCases() {
		t.Run(test.name, func(t *testing.T) {
			var result Result
			checkLocalTarget(&result, test.values, "native")
			if result.Valid() != test.valid {
				t.Fatalf("valid=%v, want %v: %#v", result.Valid(), test.valid, result.Checks)
			}
		})
	}
}

func TestNativeTargetGuardsMatchRuntimeValidation(t *testing.T) {
	root := guardTestRoot(t)
	contents, err := os.ReadFile(filepath.Join(root, "scripts", "native_runtime.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// Extract only the validation function. Sourcing the runtime entry point
	// would also run its action dispatcher and could invoke PostgreSQL tools.
	_, function, ok := strings.Cut(string(contents), "\nvalidate_target() {\n")
	if !ok {
		t.Fatal("native validate_target function not found")
	}
	function, _, ok = strings.Cut(function, "\n}\n\nnative_bindir() {")
	if !ok {
		t.Fatal("native validate_target function end not found")
	}
	script := "set -euo pipefail\nREPO_DIR=$1\ndie() { exit 2; }\nvalidate_target() {\n" + function + "\n}\nvalidate_target\n"
	for _, test := range nativeGuardCases() {
		t.Run(test.name, func(t *testing.T) {
			var result Result
			checkLocalTarget(&result, test.values, "native")
			cmd := exec.Command("bash", "-c", script, "native-guard-test", root)
			cmd.Env = guardTestEnv(test.values)
			output, err := cmd.CombinedOutput()
			if result.Valid() != (err == nil) {
				t.Fatalf("doctor valid=%v, runtime err=%v, output=%q; checks=%#v", result.Valid(), err, output, result.Checks)
			}
		})
	}
}

func TestTargetGuardStatuses(t *testing.T) {
	for _, test := range []struct {
		name    string
		runtime string
		values  map[string]string
		check   string
		status  Status
	}{
		{"compatible host bypass", "docker", map[string]string{"ALLOW_NONLOCAL_PG": "1"}, "local target guard", Warn},
		{"compatible database bypass", "docker", map[string]string{"ALLOW_SYSTEM_DB": "1"}, "system db guard", Warn},
		{"experiment host bypass forbidden", "docker", map[string]string{"PGWORKBENCH_EXPERIMENT_MODE": "1", "ALLOW_NONLOCAL_PG": "1"}, "local target guard", Fail},
		{"experiment database bypass forbidden", "docker", map[string]string{"PGWORKBENCH_EXPERIMENT_MODE": "1", "ALLOW_SYSTEM_DB": "1"}, "system db guard", Fail},
		{"native host cannot be bypassed", "native", map[string]string{"POSTGRES_HOST": "::1", "ALLOW_NONLOCAL_PG": "1"}, "local target guard", Fail},
		{"native port invalid", "native", map[string]string{"POSTGRES_PORT": "65536"}, "native port guard", Fail},
		{"native user invalid", "native", map[string]string{"POSTGRES_USER": "hyphen-user"}, "native user guard", Fail},
		{"native database invalid", "native", map[string]string{"POSTGRES_DB": "hyphen-db"}, "native database guard", Fail},
	} {
		t.Run(test.name, func(t *testing.T) {
			var result Result
			checkLocalTarget(&result, test.values, test.runtime)
			assertCheck(t, result, test.status, test.check)
		})
	}
}

type guardCase struct {
	name   string
	values map[string]string
	valid  bool
}

func targetGuardCases() []guardCase {
	cases := []guardCase{{"defaults", nil, true}}
	for _, mode := range []string{"", "0", "1", "2", "true", " 1"} {
		cases = append(cases, guardCase{"mode/" + mode, map[string]string{"PGWORKBENCH_EXPERIMENT_MODE": mode}, mode == "" || mode == "0" || mode == "1"})
	}
	for _, host := range []string{"", "127.0.0.1", "localhost", "::1", "postgres", "LOCALHOST", "localhost ", " 127.0.0.1", "127.0.0.2", "db.example.invalid"} {
		for _, mode := range []string{"0", "1"} {
			for _, allow := range []string{"0", "1", "2"} {
				valid := host == "" || host == "127.0.0.1" || host == "localhost" || host == "::1"
				if mode == "0" {
					valid = valid || host == "postgres" || allow == "1"
				} else {
					valid = valid && allow == "0"
				}
				cases = append(cases, guardCase{"host/" + host + "/mode=" + mode + "/allow=" + allow, map[string]string{"POSTGRES_HOST": host, "PGWORKBENCH_EXPERIMENT_MODE": mode, "ALLOW_NONLOCAL_PG": allow}, valid})
			}
		}
	}
	for _, db := range []string{"", "workbench", "postgres", "template0", "template1", "POSTGRES", " postgres"} {
		for _, mode := range []string{"0", "1"} {
			for _, allow := range []string{"", "0", "1", "2"} {
				valid := db != "postgres" && db != "template0" && db != "template1"
				if mode == "0" {
					valid = valid || allow == "1"
				} else {
					valid = valid && (allow == "0" || allow == "")
				}
				cases = append(cases, guardCase{"db/" + db + "/mode=" + mode + "/allow=" + allow, map[string]string{"POSTGRES_DB": db, "PGWORKBENCH_EXPERIMENT_MODE": mode, "ALLOW_SYSTEM_DB": allow}, valid})
			}
		}
	}
	for _, key := range []string{"POSTGRES_REPLICA_HOST", "POSTGRES_LOGICAL_SUBSCRIBER_HOST", "POSTGRES_UPGRADE_OLD_HOST", "POSTGRES_UPGRADE_NEW_HOST", "PGBOUNCER_HOST"} {
		for _, host := range []string{"", "127.0.0.1", "localhost", "::1", "postgres", "localhost ", "db.example.invalid"} {
			valid := host == "" || host == "127.0.0.1" || host == "localhost" || host == "::1"
			cases = append(cases, guardCase{"experiment/" + key + "/" + host, map[string]string{"PGWORKBENCH_EXPERIMENT_MODE": "1", key: host}, valid})
			cases = append(cases, guardCase{"compatible/" + key + "/" + host, map[string]string{key: host}, true})
		}
	}
	return cases
}

func nativeGuardCases() []guardCase {
	cases := []guardCase{{"defaults", nil, true}}
	for _, host := range []string{"", "127.0.0.1", "localhost", "::1", "postgres", "LOCALHOST", "localhost ", "db.example.invalid"} {
		for _, allow := range []string{"0", "1"} {
			cases = append(cases, guardCase{"host/" + host + "/allow=" + allow, map[string]string{"POSTGRES_HOST": host, "ALLOW_NONLOCAL_PG": allow}, host == "" || host == "127.0.0.1" || host == "localhost"})
		}
	}
	for _, port := range []struct {
		value string
		valid bool
	}{
		{"", true}, {"0", false}, {"1023", false}, {"1024", true}, {"55433", true}, {"65535", true}, {"65536", false},
		{"01024", true}, {"0000055433", true}, {"00000000000000000000000000000000000000000000000000000000001024", true},
		{"+55433", false}, {"-55433", false}, {" 55433", false}, {"55433 ", false}, {"55_433", false}, {"0xd889", false},
		{"55433.0", false}, {"123abc", false}, {"１２３４", false}, {"99999999999999999999999999999999999999", false},
	} {
		cases = append(cases, guardCase{"port/" + port.value, map[string]string{"POSTGRES_PORT": port.value}, port.valid})
	}
	for _, key := range []string{"POSTGRES_USER", "POSTGRES_DB"} {
		for _, identifier := range []struct {
			value string
			valid bool
		}{
			{"", true}, {"workbench", true}, {"_test123", true}, {"USER_01", true}, {"1test", false}, {"test-name", false},
			{"test.name", false}, {"test$name", false}, {" test", false}, {"test ", false}, {"test\n", false}, {"тест", false},
		} {
			cases = append(cases, guardCase{key + "/" + identifier.value, map[string]string{key: identifier.value}, identifier.valid})
		}
	}
	cases = append(cases,
		guardCase{"system db", map[string]string{"POSTGRES_DB": "postgres"}, false},
		guardCase{"system db allowed", map[string]string{"POSTGRES_DB": "postgres", "ALLOW_SYSTEM_DB": "1"}, true},
		guardCase{"experiment system db forbidden", map[string]string{"POSTGRES_DB": "postgres", "ALLOW_SYSTEM_DB": "1", "PGWORKBENCH_EXPERIMENT_MODE": "1"}, false},
		guardCase{"experiment remote replica", map[string]string{"POSTGRES_REPLICA_HOST": "db.example.invalid", "PGWORKBENCH_EXPERIMENT_MODE": "1"}, false},
		guardCase{"empty password defaults", map[string]string{"POSTGRES_PASSWORD": ""}, true},
	)
	return cases
}

func guardTestRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func guardTestEnv(values map[string]string) []string {
	env := []string{"PATH=" + os.Getenv("PATH")}
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	sort.Strings(env)
	return env
}
