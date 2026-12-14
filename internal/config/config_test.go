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
	t.Setenv("QITS_PROJECTS_RESERVED_SLUGS", "")
	t.Setenv("QITS_PROJECTS_DISPATCH_OWNED", "")
	os.Unsetenv("QITS_EVENTSTREAM_NAME_PREFIX")
}

func TestLoadDefaults(t *testing.T) {
	set(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":8080" || c.DBRetryDeadline != 15*time.Second || c.EventPrefix != ShadowPrefix ||
		c.GithostURL != "https://githost.qits.example.test" || c.WorkspacesURL != "https://workspaces.qits.example.test" || len(c.ReservedEnvironments) != 0 {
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
		t.Setenv("QITS_PROJECTS_DB_RETRY_DEADLINE", v)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QITS_PROJECTS_DB_RETRY_DEADLINE") {
			t.Fatalf("%q: %v", v, err)
		}
	}
}

// The event prefix: unset is the shadow prefix, set but empty is none, and a
// bad one stops the start.
func TestLoadEventPrefix(t *testing.T) {
	set(t)
	t.Setenv("QITS_EVENTSTREAM_NAME_PREFIX", "")
	if c, err := Load(); err != nil || c.EventPrefix != "" {
		t.Fatalf("empty: %+v %v", c, err)
	}
	t.Setenv("QITS_EVENTSTREAM_NAME_PREFIX", "trial.")
	if c, err := Load(); err != nil || c.EventPrefix != "trial." {
		t.Fatalf("trial: %+v %v", c, err)
	}
	t.Setenv("QITS_EVENTSTREAM_NAME_PREFIX", "1 bad")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QITS_EVENTSTREAM_NAME_PREFIX") {
		t.Fatalf("bad: %v", err)
	}
}

// The githost: its own setting, else derived from the domain, else the start
// stops. The reserved environment names are read lower case.
func TestLoadGithostAndReservedSlugs(t *testing.T) {
	set(t)
	t.Setenv("QITS_PROJECTS_GITHOST_URL", "http://githost.local:8080/")
	t.Setenv("QITS_PROJECTS_RESERVED_SLUGS", " Dev, ,prod")
	c, err := Load()
	if err != nil || c.GithostURL != "http://githost.local:8080" || strings.Join(c.ReservedEnvironments, ",") != "dev,prod" {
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

// deskNames are every desk setting, unset by deskEnv.
var deskNames = []string{"QITS_PROJECTS_DESKS_OWNED", "QITS_PROJECTS_SYSTEM_URL", "QITS_PROJECTS_AGENT_IMAGE_REPO",
	"QITS_PROJECTS_AGENT_IMAGE_VERSION", "QITS_PROJECTS_REFINEMENT_IMAGE_REPO", "QITS_PROJECTS_REFINEMENT_IMAGE_VERSION",
	"QITS_PROJECTS_DAEMON_API_TOKEN", "QITS_PROJECTS_DAEMON_API_PORT", "QITS_PROJECTS_DAEMON_HOOKS_PORT",
	"QITS_PROJECTS_AGENT_CONFIGURATION_PATH", "QITS_PROJECTS_AGENT_TIMEZONE", "QITS_PROJECTS_AGENT_USER",
	"QITS_PROJECTS_AGENT_MEMORY_LIMIT", "QITS_PROJECTS_AGENT_CPUS", "QITS_PROJECTS_AGENT_PIDS_LIMIT",
	"QITS_PROJECTS_AGENT_OOM_SCORE_ADJ", "QITS_PROJECTS_GIT_NAME", "QITS_PROJECTS_GIT_EMAIL", "QITS_TRUST_ANCHORS",
	"QITS_PROJECTS_AGENT_IDLE_TIMEOUT", "QITS_PROJECTS_DESK_SWEEP_INTERVAL", "QITS_PROJECTS_DESK_TRIGGERS_WINDOW",
	"QITS_PROJECTS_DESK_TRIGGERS_SWEEP_INTERVAL", "QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP", "QITS_PROJECTS_DESK_TRIGGERS_CONFIRM_WITHIN",
	"QITS_PROJECTS_AGENT_STALE_QUIET_WINDOW"}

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
	if d.Owned || d.SystemURL != "" || d.AgentImageRepo != "registry.qits.example.test/qits/project-agent" ||
		d.RefinementImageRepo != "registry.qits.example.test/qits/workspace" || d.AgentImageVersion != pinned(t) ||
		d.DaemonAPIToken != "qits-projects-daemon" || d.DaemonAPIPort != 13338 || d.HooksPort != 13337 ||
		d.ConfigurationPath != "/tmp/qits/agent-configuration.json" || d.User != "1000" || d.Memory != "2g" ||
		d.PidsLimit != nil || d.OomScoreAdj != 800 || d.GitName != "qits" || d.GitEmail != "qits@local" ||
		d.IdleTimeout != 4*time.Hour || d.SweepInterval != time.Minute || d.TriggerWindow != 15*time.Minute ||
		d.TriggerSweepInterval != 30*time.Second || d.TriggerGiveUp != 4*time.Hour || d.TriggerConfirmWithin != time.Minute {
		t.Fatalf("%+v", d)
	}
}

func TestTheDeskSettings(t *testing.T) {
	deskEnv(t)
	t.Setenv("QITS_PROJECTS_DESKS_OWNED", "TRUE")
	t.Setenv("QITS_PROJECTS_AGENT_PIDS_LIMIT", "64")
	t.Setenv("QITS_PROJECTS_AGENT_CONFIGURATION_PATH", "")
	t.Setenv("QITS_PROJECTS_DAEMON_API_PORT", "9000")
	t.Setenv("QITS_TRUST_ANCHORS", " pem ")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	d := c.Desk
	if !d.Owned || d.SystemURL != "https://system.qits.example.test" || *d.PidsLimit != 64 || d.ConfigurationPath != "" ||
		d.DaemonAPIPort != 9000 || d.TrustAnchors != "pem" {
		t.Fatalf("%+v", d)
	}
}

// pinned is the qits/project-agent version docker/Dockerfile pins, read
// from the file itself.
func pinned(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../docker/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^ARG PROJECT_AGENT_IMAGE=\S+/qits/project-agent:(\S+)$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("docker/Dockerfile pins no qits/project-agent")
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
	for name, value := range map[string]string{"QITS_PROJECTS_DESKS_OWNED": "yes", "QITS_PROJECTS_AGENT_PIDS_LIMIT": "0",
		"QITS_PROJECTS_DAEMON_API_PORT": "x", "QITS_PROJECTS_DAEMON_HOOKS_PORT": "70000",
		"QITS_PROJECTS_AGENT_OOM_SCORE_ADJ": "high", "QITS_PROJECTS_AGENT_IDLE_TIMEOUT": "never",
		"QITS_PROJECTS_DESK_SWEEP_INTERVAL": "-1s", "QITS_PROJECTS_SYSTEM_URL": "ftp://x",
		"QITS_PROJECTS_DESK_TRIGGERS_WINDOW": "0s", "QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP": "soon",
		"QITS_PROJECTS_AGENT_STALE_QUIET_WINDOW": "later"} {
		deskEnv(t)
		t.Setenv(name, value)
		if name == "QITS_PROJECTS_SYSTEM_URL" {
			t.Setenv("QITS_PROJECTS_DESKS_OWNED", "true")
		}
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%s: %v", name, value, err)
		}
	}
}

// The dispatch switch: off unless set, on when true, and any other word
// refuses the start.
func TestTheDispatchSwitch(t *testing.T) {
	set(t)
	if c, err := Load(); err != nil || c.DispatchOwned {
		t.Fatalf("unset: %v %v", c.DispatchOwned, err)
	}
	t.Setenv("QITS_PROJECTS_DISPATCH_OWNED", "true")
	if c, err := Load(); err != nil || !c.DispatchOwned || c.Desk.SystemURL == "" {
		t.Fatalf("true: %v %v %q", c.DispatchOwned, err, c.Desk.SystemURL)
	}
	t.Setenv("QITS_PROJECTS_DISPATCH_OWNED", "on")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QITS_PROJECTS_DISPATCH_OWNED") {
		t.Fatalf("on: %v", err)
	}
}

// Zero or less turns the idle rule and the quiet roll off (Java
// RecentUseDemand and FrontDeskSpecRoll.quiet); unset is the default.
func TestZeroDisables(t *testing.T) {
	for v, want := range map[string]time.Duration{"0": Never, "PT0S": Never, "-1h": Never, "2h": 2 * time.Hour, "": DefaultIdleTimeout} {
		deskEnv(t)
		t.Setenv("QITS_PROJECTS_AGENT_IDLE_TIMEOUT", v)
		t.Setenv("QITS_PROJECTS_AGENT_STALE_QUIET_WINDOW", v)
		c, err := Load()
		if err != nil || c.Desk.IdleTimeout != want || (v != "" && c.Desk.QuietWindow != want) {
			t.Fatalf("%q: %v %v %v", v, c.Desk.IdleTimeout, c.Desk.QuietWindow, err)
		}
	}
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	old := now.Add(-5 * time.Hour)
	var unset Desk
	if unset.Idle() != DefaultIdleTimeout || unset.Quiet() != DefaultQuietWindow || unset.Recent(&old, now) ||
		unset.Recent(nil, now) || !unset.IdleFloor(now).Equal(now.Add(-DefaultIdleTimeout)) {
		t.Fatal("unset is the default")
	}
	off := Desk{IdleTimeout: Never, QuietWindow: Never}
	if off.Idle() != 0 || off.Quiet() != 0 || !off.Recent(&old, now) || off.Recent(nil, now) || off.IdleFloor(now).Unix() != 0 {
		t.Fatal("off never expires")
	}
	set := Desk{IdleTimeout: 6 * time.Hour}
	if !set.Recent(&old, now) {
		t.Fatal("set")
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
