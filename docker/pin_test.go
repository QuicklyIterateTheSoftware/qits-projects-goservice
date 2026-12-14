package docker

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The build's own Dockerfile pins a calver of qits/project-agent, and the
// embedded copy is the file on disk.
func TestTheDockerfilePinsTheProjectAgent(t *testing.T) {
	raw, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != dockerfile {
		t.Fatal("the embedded Dockerfile is not the one on disk")
	}
	v, err := ProjectAgentVersion()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^\d{4}\.\d{3,4}\.\d{1,6}$`).MatchString(v) {
		t.Fatalf("not a released version: %q", v)
	}
	want := "ARG " + ProjectAgentArg + "=registry.qits.${QITS_DOMAIN}/" + ProjectAgentImage + ":" + v + "\n"
	if !strings.Contains(dockerfile, want) {
		t.Fatalf("the pin is not the one line the bump train edits: want %q", want)
	}
}

func TestThePinsShape(t *testing.T) {
	for file, want := range map[string]string{
		"ARG PROJECT_AGENT_IMAGE=registry.qits.${QITS_DOMAIN}/qits/project-agent:2026.1213.233815\n": "2026.1213.233815",
		"ARG A=1 PROJECT_AGENT_IMAGE=localhost:5000/qits/project-agent:v1":                           "v1",
		"arg PROJECT_AGENT_IMAGE=qits/project-agent:v2\r\n":                                          "v2",
	} {
		if got, err := projectAgentVersion(file); err != nil || got != want {
			t.Errorf("%q: %q %v", file, got, err)
		}
	}
	for _, file := range []string{
		"",
		"ARG PROJECT_AGENT_IMAGE",
		"ARG PROJECT_AGENT_IMAGE=registry.qits.x/qits/project-agent",
		"ARG PROJECT_AGENT_IMAGE=registry.qits.x/qits/workspace:1",
		"ARG PROJECT_AGENT_IMAGE=registry.qits.x/qits/project-agent:${V}",
		"ARG PROJECT_AGENT_IMAGE=qits/project-agent:1\nARG PROJECT_AGENT_IMAGE=qits/project-agent:2",
		"# ARG PROJECT_AGENT_IMAGE=qits/project-agent:1",
	} {
		if got, err := projectAgentVersion(file); err == nil {
			t.Errorf("%q: read %q", file, got)
		}
	}
}
