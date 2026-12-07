package config

import (
	"os"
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
