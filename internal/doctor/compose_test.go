package doctor

import (
	"reflect"
	"strings"
	"testing"
)

func TestComposeProbePrefixes(t *testing.T) {
	for _, command := range [][]string{
		{"docker", "compose"},
		{"docker-compose"},
		{"/opt/bin/docker", "--context", "test", "compose"},
		{"./bin/docker", "--context=compose", "--host=unix:///test.sock", "compose"},
		{"docker", "--config", "compose", "--context", "compose", "compose"},
		{"docker", "-c", "test", "-Hunix:///test.sock", "-l=error", "--tls", "--tlsverify=false", "compose"},
		{"docker", "--tlscacert", "ca.pem", "--tlscert=client.pem", "--tlskey", "key.pem", "-D", "compose"},
		{"docker", "compose", "--file", "compose.test.yaml", "--env-file=test.env", "--profile", "test"},
		{"docker", "compose", "-fcompose.yaml", "-poverride", "--project-directory", "workspace", "--parallel", "-1"},
		{"docker", "compose", "--all-resources", "--ansi=never", "--compatibility=false", "--progress", "quiet"},
		{"docker", "compose", "--dry-run=true"},
		{"/opt/bin/docker-compose", "--project-name=example", "--file", "up"},
		{"docker-compose", "-f=compose.yaml", "-p", "example"},
	} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			if err := validateComposeProbe(command); err != nil {
				t.Fatalf("expected safe prefix: %v", err)
			}
		})
	}
}

func TestComposeProbeRejectsCommandsAndUnknownOptions(t *testing.T) {
	for _, command := range [][]string{
		nil, {}, {""}, {"docker"}, {"compose"},
		{"touch", "marker"}, {"sh", "-c", "private-sentinel"}, {"env", "docker", "compose"},
		{"compose-wrapper"}, {"docker", "up"}, {"docker", "compose", "up"},
		{"docker", "compose", "down", "private-sentinel"}, {"docker-compose", "rm", "--force"},
		{"docker", "--", "compose"}, {"docker", "compose", "--"},
		{"docker", "--help", "compose"}, {"docker", "--version", "compose"},
		{"docker", "-v", "compose"}, {"docker", "compose", "-h"},
		{"docker", "compose", "--help=false"}, {"docker-compose", "version"},
		{"docker", "--context"}, {"docker", "--context", "compose"},
		{"docker", "compose", "--file"}, {"docker-compose", "-p"},
		{"docker", "--unknown=private-sentinel", "compose"},
		{"docker", "compose", "--unknown", "private-sentinel"},
		{"docker", "--debug=private-sentinel", "compose"},
		{"docker", "compose", "--compatibility", "false"},
		{"docker", "compose", "--project-name", "example", "up"},
		{"docker", "-Dctest", "compose"},
	} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			err := validateComposeProbe(command)
			if err == nil {
				t.Fatal("expected unsafe or unsupported prefix to fail")
			}
			if strings.Contains(err.Error(), "private-sentinel") {
				t.Fatal("error disclosed command arguments")
			}
		})
	}
}

func TestDockerProbePrefixPreservesConfiguredConnection(t *testing.T) {
	for _, test := range []struct {
		compose []string
		want    []string
	}{
		{[]string{"docker", "compose"}, []string{"docker"}},
		{[]string{"/opt/bin/docker", "--context", "example", "compose", "--file", "test.yaml"}, []string{"/opt/bin/docker", "--context", "example"}},
		{[]string{"docker", "--context", "compose", "--config", "compose", "compose"}, []string{"docker", "--context", "compose", "--config", "compose"}},
		{[]string{"docker", "--context=compose", "-Hunix:///test.sock", "compose"}, []string{"docker", "--context=compose", "-Hunix:///test.sock"}},
		{[]string{"docker-compose", "--file", "test.yaml"}, []string{"docker"}},
		{nil, []string{"docker"}},
	} {
		t.Run(strings.Join(test.compose, " "), func(t *testing.T) {
			got := dockerProbePrefix(test.compose)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("got %#v, want %#v", got, test.want)
			}
			if len(got) > 0 && len(test.compose) > 0 && test.compose[0] != "docker-compose" {
				original := test.compose[0]
				got[0] = "changed"
				if test.compose[0] != original {
					t.Fatal("returned prefix aliases the configuration")
				}
			}
		})
	}
}
