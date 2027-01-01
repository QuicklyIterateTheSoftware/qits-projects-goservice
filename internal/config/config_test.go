package config

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// set gives every required setting a value.
func set(t *testing.T) {
	t.Helper()
	for _, name := range Required {
		t.Setenv(name, "x")
	}
	t.Setenv("QITS_HTTP_ADDR", "")
	t.Setenv("QITS_PROJECTS_DB_RETRY_DEADLINE", "")
	t.Setenv("QITS_DOMAIN", "example.test")
	t.Setenv("QITS_PROJECTS_GITHOST_URL", "")
	t.Setenv("QITS_PROJECTS_WORKSPACES_URL", "")
	t.Setenv("QITS_PROJECTS_RELEASE_URL", "")
	t.Setenv("QITS_PROJECTS_DEPLOYMENTS_URL", "")
	t.Setenv("QITS_PROJECTS_PUBLIC_URL", "")
	t.Setenv("QITS_PROJECTS_NODES_URL", "")
}

func TestLoadDefaults(t *testing.T) {
	set(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":8080" || c.DBRetryDeadline != 15*time.Second || c.OrphanSweepInterval != 5*time.Minute ||
		c.GithostURL != "https://githost.qits.example.test" || c.WorkspacesURL != "https://workspaces.qits.example.test" ||
		c.ReleaseURL != "https://release.qits.example.test" ||
		c.DeploymentsURL != "https://deployments.qits.example.test" ||
		c.PublicURL != "https://projects.qits.example.test" {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestLoadReadsSettings(t *testing.T) {
	set(t)
	t.Setenv("QITS_HTTP_ADDR", "127.0.0.1:9000")
	for in, want := range map[string]time.Duration{"20s": 20 * time.Second, "20S": 20 * time.Second, "PT1M": time.Minute} {
		t.Setenv("QITS_PROJECTS_DB_RETRY_DEADLINE", in)
		c, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if c.Addr != "127.0.0.1:9000" || c.DBRetryDeadline != want {
			t.Fatalf("%s: %+v", in, c)
		}
	}
}

// Each required setting that is missing or blank stops the start, and the
// error names it.
func TestLoadRefusesAMissingSetting(t *testing.T) {
	for _, name := range Required {
		for _, value := range []string{"", "  "} {
			t.Run(name+"="+value, func(t *testing.T) {
				set(t)
				t.Setenv(name, value)
				_, err := Load()
				if err == nil || !strings.Contains(err.Error(), name) {
					t.Fatalf("got %v, want an error naming %s", err, name)
				}
			})
		}
	}
}

// With nothing set, the error names every required setting at once.
func TestLoadNamesEveryMissingSetting(t *testing.T) {
	for _, name := range Required {
		t.Setenv(name, "")
	}
	_, err := Load()
	if err == nil {
		t.Fatal("started without settings")
	}
	for _, name := range Required {
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("%v does not name %s", err, name)
		}
	}
}

func TestLoadRefusesABadDuration(t *testing.T) {
	for _, v := range []string{"soon", "-5s", "0s"} {
		set(t)
		for _, name := range []string{"QITS_PROJECTS_DB_RETRY_DEADLINE", "QITS_PROJECTS_ORPHANED_WORK_SWEEP_INTERVAL"} {
			t.Setenv(name, v)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("%q: %v", v, err)
			}
			t.Setenv(name, "")
		}
	}
}

// The githost: its own setting, else derived from the domain, else the start
// stops. A setting that is gone, as an older bootstrap still writes it, is
// ignored.
func TestLoadGithost(t *testing.T) {
	set(t)
	t.Setenv("QITS_PROJECTS_GITHOST_URL", "http://githost.local:8080/")
	t.Setenv("QITS_PROJECTS_RESERVED_SLUGS", "dev")
	c, err := Load()
	if err != nil || c.GithostURL != "http://githost.local:8080" {
		t.Fatalf("%+v %v", c, err)
	}
	t.Setenv("QITS_PROJECTS_GITHOST_URL", "ftp://x")
	if _, err := Load(); err == nil {
		t.Fatal("an ftp githost")
	}
	t.Setenv("QITS_PROJECTS_GITHOST_URL", "")
	t.Setenv("QITS_DOMAIN", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QITS_PROJECTS_GITHOST_URL") {
		t.Fatalf("no githost: %v", err)
	}
}

// qits-workspaces: its own setting, else derived from the domain, else the
// start stops.
func TestLoadWorkspaces(t *testing.T) {
	set(t)
	t.Setenv("QITS_PROJECTS_WORKSPACES_URL", "http://workspaces.local:8080/")
	c, err := Load()
	if err != nil || c.WorkspacesURL != "http://workspaces.local:8080" {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range []string{"ftp://x", "http://", "http://x?a=1", "http://u@x"} {
		t.Setenv("QITS_PROJECTS_WORKSPACES_URL", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QITS_PROJECTS_WORKSPACES_URL") {
			t.Fatalf("%s: %v", bad, err)
		}
	}
	t.Setenv("QITS_PROJECTS_WORKSPACES_URL", "")
	t.Setenv("QITS_PROJECTS_GITHOST_URL", "http://githost.local")
	t.Setenv("QITS_DOMAIN", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QITS_PROJECTS_WORKSPACES_URL") {
		t.Fatalf("no workspaces: %v", err)
	}
}

// The nodes control service: its own setting, else derived from the domain,
// else none, which does not stop the start.
func TestLoadNodes(t *testing.T) {
	set(t)
	for _, c := range []struct{ setting, domain, want string }{
		{"", "example.test", "https://nodes.example.test"},
		{"http://nodes.local:8080/", "example.test", "http://nodes.local:8080"},
		{"", "", ""},
	} {
		t.Setenv("QITS_PROJECTS_NODES_URL", c.setting)
		for _, name := range []string{"GITHOST", "WORKSPACES", "RELEASE", "DEPLOYMENTS", "SYSTEM", "PUBLIC"} {
			t.Setenv("QITS_PROJECTS_"+name+"_URL", "http://x")
		}
		t.Setenv("QITS_DOMAIN", c.domain)
		if got, err := Load(); err != nil || got.NodesURL != c.want {
			t.Errorf("%+v: %q %v", c, got.NodesURL, err)
		}
	}
	t.Setenv("QITS_PROJECTS_NODES_URL", "ftp://x")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QITS_PROJECTS_NODES_URL") {
		t.Fatal(err)
	}
}

// deskNames are every desk setting, unset by deskEnv.
var deskNames = []string{"QITS_PROJECTS_AGENT_IMAGE_REPO",
	"QITS_PROJECTS_AGENT_IMAGE_VERSION", "QITS_PROJECTS_REFINEMENT_IMAGE_REPO", "QITS_PROJECTS_REFINEMENT_IMAGE_VERSION",
	"QITS_PROJECTS_AGENT_IDLE_TIMEOUT", "QITS_PROJECTS_REFINER_IDLE_TIMEOUT", "QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT", "QITS_PROJECTS_DESK_SWEEP_INTERVAL",
	"QITS_PROJECTS_DESK_TRIGGERS_SWEEP_INTERVAL", "QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP", "QITS_PROJECTS_DESK_TRIGGERS_CONFIRM_WITHIN"}

func deskEnv(t *testing.T) {
	t.Helper()
	set(t)
	for _, n := range deskNames {
		t.Setenv(n, "")
		os.Unsetenv(n)
	}
}

func TestTheDeskDefaults(t *testing.T) {
	deskEnv(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	d := c.Desk
	if d.AgentImageRepo != "registry.qits.example.test/qits/workspace" ||
		d.RefinementImageRepo != "registry.qits.example.test/qits/workspace" || d.AgentImageVersion != pinned(t) ||
		d.IdleTimeout != 4*time.Hour || d.RefinerIdleTimeout != time.Hour || d.SweepInterval != time.Minute ||
		d.TriggerSweepInterval != 30*time.Second || d.TriggerGiveUp != 4*time.Hour || d.TriggerConfirmWithin != time.Minute || d.TriggerIdleWithin != 3*time.Minute {
		t.Fatalf("%+v", d)
	}
}

// pinned is the qits/workspace version docker/Dockerfile.pins pins, read
// from the file itself.
func pinned(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../docker/Dockerfile.pins")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^ARG WORKSPACE_IMAGE=\S+/qits/workspace:(\S+)$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("docker/Dockerfile.pins pins no qits/workspace")
	}
	return string(m[1])
}

// The desk image's version is the bumped pin, never a deployment setting:
// the retired QITS_PROJECTS_AGENT_IMAGE_VERSION is ignored (qits-3926).
func TestTheDeskImageIsThePinNotASetting(t *testing.T) {
	deskEnv(t)
	t.Setenv("QITS_PROJECTS_AGENT_IMAGE_VERSION", "2026.1211.100247")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Desk.AgentImageVersion != pinned(t) || c.Desk.AgentImageVersion == "2026.1211.100247" {
		t.Fatalf("the desk image version: %q, the pin: %q", c.Desk.AgentImageVersion, pinned(t))
	}
}

func TestBadDeskSettings(t *testing.T) {
	for name, value := range map[string]string{"QITS_PROJECTS_AGENT_IDLE_TIMEOUT": "never",
		"QITS_PROJECTS_REFINER_IDLE_TIMEOUT":         "never",
		"QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT":      "never",
		"QITS_PROJECTS_DESK_SWEEP_INTERVAL":          "-1s",
		"QITS_PROJECTS_DESK_TRIGGERS_SWEEP_INTERVAL": "0s", "QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP": "soon"} {
		deskEnv(t)
		t.Setenv(name, value)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%s: %v", name, value, err)
		}
	}
}

// Zero or less turns the idle rule off (Java RecentUseDemand); unset is the
// default.
func TestZeroDisables(t *testing.T) {
	for v, want := range map[string]time.Duration{"0": Never, "PT0S": Never, "-1h": Never, "2h": 2 * time.Hour, "": DefaultIdleTimeout} {
		deskEnv(t)
		t.Setenv("QITS_PROJECTS_AGENT_IDLE_TIMEOUT", v)
		c, err := Load()
		if err != nil || c.Desk.IdleTimeout != want {
			t.Fatalf("%q: %v %v", v, c.Desk.IdleTimeout, err)
		}
	}
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	old := now.Add(-5 * time.Hour)
	var unset Desk
	if unset.Idle() != DefaultIdleTimeout || unset.Recent(&old, now) ||
		unset.Recent(nil, now) {
		t.Fatal("unset is the default")
	}
	off := Desk{IdleTimeout: Never}
	if off.Idle() != 0 || !off.Recent(&old, now) || off.Recent(nil, now) {
		t.Fatal("off never expires")
	}
	set := Desk{IdleTimeout: 6 * time.Hour}
	if !set.Recent(&old, now) {
		t.Fatal("set")
	}
}

// The Refiner's hour is a setting of its own (qits-5412), with fallback to the
// legacy QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT env var (qits-6153).
func TestTheRefinersIdleTimeout(t *testing.T) {
	for _, env := range []string{"QITS_PROJECTS_REFINER_IDLE_TIMEOUT", "QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT"} {
		for v, want := range map[string]time.Duration{"0": 0, "-1h": 0, "PT30M": 30 * time.Minute, "": time.Hour} {
			deskEnv(t)
			t.Setenv(env, v)
			c, err := Load()
			if err != nil || c.Desk.RefinerIdle() != want || c.Desk.Idle() != DefaultIdleTimeout {
				t.Fatalf("%s=%q: %v %v", env, v, c.Desk.RefinerIdle(), err)
			}
		}
	}
	// QITS_PROJECTS_REFINER_IDLE_TIMEOUT takes precedence over legacy QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT.
	deskEnv(t)
	t.Setenv("QITS_PROJECTS_REFINER_IDLE_TIMEOUT", "25m")
	t.Setenv("QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT", "2h")
	c, err := Load()
	if err != nil || c.Desk.RefinerIdle() != 25*time.Minute {
		t.Fatalf("precedence: %v %v", c.Desk.RefinerIdle(), err)
	}
	// Primary set to 0 disables idle timeout even when legacy fallback is positive.
	deskEnv(t)
	t.Setenv("QITS_PROJECTS_REFINER_IDLE_TIMEOUT", "0")
	t.Setenv("QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT", "2h")
	c, err = Load()
	if err != nil || c.Desk.RefinerIdle() != 0 {
		t.Fatalf("primary zero precedence: %v %v", c.Desk.RefinerIdle(), err)
	}
	if (Desk{}).RefinerIdle() != time.Hour {
		t.Fatal("unset is the default")
	}
}

// Direct ingress (qits-3260): on by default, each part a setting; a value
// that is not a boolean refuses to start.
func TestTheIngressSettings(t *testing.T) {
	set(t)
	names := []string{"QITS_INGRESS_TLS_ENABLED", "QITS_INGRESS_AUTH_ENABLED", "QITS_INGRESS_CORS_ENABLED"}
	for _, k := range append(names, "QITS_HTTPS_ADDR") {
		t.Setenv(k, "")
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":8080" || c.TLSAddr != ":443" || c.Ingress != (Ingress{TLS: true, Gate: true, CORS: true}) {
		t.Fatalf("%+v %+v", c.TLSAddr, c.Ingress)
	}
	t.Setenv("QITS_HTTPS_ADDR", ":9443")
	for _, k := range names {
		t.Setenv(k, "false")
	}
	if c, err := Load(); err != nil || c.TLSAddr != ":9443" || c.Ingress != (Ingress{}) {
		t.Fatalf("%+v %v", c.Ingress, err)
	}
	for _, k := range names {
		t.Setenv(k, "off-ish")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), k) {
			t.Fatalf("%s: %v", k, err)
		}
		t.Setenv(k, "")
	}
}

// The image store's public origin: its own setting, else derived from the
// domain, else the start stops.
func TestLoadPublicURL(t *testing.T) {
	set(t)
	t.Setenv("QITS_PROJECTS_PUBLIC_URL", "https://projects-go.qits.example.test/")
	c, err := Load()
	if err != nil || c.PublicURL != "https://projects-go.qits.example.test" {
		t.Fatalf("%+v %v", c, err)
	}
	t.Setenv("QITS_PROJECTS_PUBLIC_URL", "ftp://x")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QITS_PROJECTS_PUBLIC_URL") {
		t.Fatalf("an ftp origin: %v", err)
	}
	t.Setenv("QITS_PROJECTS_PUBLIC_URL", "")
	for _, name := range []string{"QITS_PROJECTS_GITHOST_URL", "QITS_PROJECTS_WORKSPACES_URL", "QITS_PROJECTS_RELEASE_URL",
		"QITS_PROJECTS_DEPLOYMENTS_URL"} {
		t.Setenv(name, "http://127.0.0.1:1")
	}
	t.Setenv("QITS_DOMAIN", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QITS_PROJECTS_PUBLIC_URL") {
		t.Fatalf("no public origin: %v", err)
	}
}

// qits-5423: the rules of a worker's work, whole in its first turn.
func TestTheWorkersPromptSaysItsRules(t *testing.T) {
	for _, has := range []string{"You take none yourself", "goes to a new subagent", "Whoever verifies an item did not implement it.",
		"A subagent that is blocked, or has to wait, reports to you and ends.", "keep its memory use in check", "give it back",
		"file an issue about the item first, and need that issue at RESOLVED", "write on each item you still hold where it stands."} {
		if !strings.Contains(DefaultWorkers.Prompt, has) {
			t.Errorf("the prompt does not say %q", has)
		}
	}
}
