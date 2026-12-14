// Package config reads the service's settings from the environment.
package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/docker"
)

// RetiredAgentImageVersion is the deployment setting that used to pick the
// desk image's version. No bump moved it, so a released image never reached
// the desks (qits-3926); the version is a bumped pin now. A deployment still
// carrying it is warned about at start and otherwise ignored.
const RetiredAgentImageVersion = "QITS_PROJECTS_AGENT_IMAGE_VERSION"

// Required are the settings the service cannot start without. The deployer
// injects them for the resources in .config/qits/deployments.yml. There is
// no default and no way to switch them off.
var Required = []string{
	"QITS_RESOURCE_DB_URL",
	"QITS_RESOURCE_EVENTSTREAM_URL",
	"QITS_RESOURCE_IDP_CLIENT_ID",
	"QITS_RESOURCE_IDP_CLIENT_SECRET",
}

// ShadowPrefix is the event name prefix when QITS_EVENTSTREAM_NAME_PREFIX is
// not set: while the Java service runs, this service's events must not be
// taken for the Java ones.
const ShadowPrefix = "shadow."

// Config is every setting the service reads. Load fills it from the
// environment; tests build it directly.
type Config struct {
	// Addr is where the HTTP server listens (QITS_HTTP_ADDR, default :8080).
	Addr string
	// TLSAddr is where the HTTPS server listens when the deployer hands over
	// a certificate (QITS_HTTPS_ADDR, default :443).
	TLSAddr string
	// Ingress says which parts of direct ingress (qits-3260) are on when the
	// deployer hands over a certificate.
	Ingress Ingress
	// DBRetryDeadline is how long a database call waits out a database that
	// is not there yet (QITS_PROJECTS_DB_RETRY_DEADLINE, default 15s;
	// "15S" and "PT15S" too).
	DBRetryDeadline time.Duration
	// EventPrefix goes before the name of every event the service publishes
	// (QITS_EVENTSTREAM_NAME_PREFIX). Unset means ShadowPrefix; set but empty
	// means no prefix. The cutover (qits-3397) sets it empty.
	EventPrefix string
	// GithostURL is the githost's origin (QITS_PROJECTS_GITHOST_URL, else
	// https://githost.qits.<QITS_DOMAIN>). Without either the start stops.
	GithostURL string
	// WorkspacesURL is qits-workspaces' origin (QITS_PROJECTS_WORKSPACES_URL,
	// else https://workspaces.qits.<QITS_DOMAIN>). Without either the start
	// stops.
	WorkspacesURL string
	// ReleaseURL is qits-release's origin (QITS_PROJECTS_RELEASE_URL,
	// else https://release.qits.<QITS_DOMAIN>).
	ReleaseURL string
	// JavaProjectsURL, when set (QITS_PROJECTS_JAVA_URL), enables read-through
	// migration from the retiring Java qits-projects-service (qits-3397).
	JavaProjectsURL string
	// Domain is the platform's domain (QITS_DOMAIN). The guide writes it as
	// "<domain>"; empty leaves the placeholder.
	Domain string
	// ReservedEnvironments are the platform's environment names, which no
	// project slug may take (QITS_PROJECTS_RESERVED_SLUGS, comma-separated).
	ReservedEnvironments []string
	// Desk is how this service runs the projects' front desks.
	Desk Desk
	// DispatchOwned turns on everything that puts agents to work or acts on
	// the platform's events (QITS_PROJECTS_DISPATCH_OWNED, default false):
	// the dispatch press reaches qits-workspaces, the phase advance hands
	// agents their turns, and the listeners on qits-release's events move
	// tickets. Off, a press answers 503, a move tells no agent, and no
	// listener is registered: the Java service owns them until the cutover
	// (qits-3397).
	DispatchOwned bool
}

// Ingress are the switches of direct ingress (qits-3260). They act only
// when the deployer sets QITS_TLS_CERT_FILE and QITS_TLS_KEY_FILE
// (`tls: wildcard`): without the certificate nothing of direct ingress is on,
// whatever they say. Each is a setting, so it can be turned off without a
// release (`qits deployments settings set`).
type Ingress struct {
	// TLS: false keeps all of direct ingress off, the certificate
	// notwithstanding (QITS_INGRESS_TLS_ENABLED, default true).
	TLS bool
	// Gate: the credential check in front of the service, on both ports
	// (QITS_INGRESS_AUTH_ENABLED, default true).
	Gate bool
	// CORS: the edge's CORS rules (QITS_INGRESS_CORS_ENABLED, default true).
	CORS bool
}

// Desk is the front desks' settings (Java qits.projects.agent-* and
// front-desk.*).
type Desk struct {
	// Owned turns on everything that acts on desk containers by itself: the
	// lease client of qits-system and the keeper that sweeps, reconciles
	// and rolls desks (QITS_PROJECTS_DESKS_OWNED, default false). Off, a
	// wanted desk waits QUEUED and no lease is asked for, ended or read:
	// the Java service owns the desks until the cutover (qits-3397). The
	// daemon's sockets and proxy are served either way.
	Owned bool
	// SystemURL is qits-system's origin (QITS_PROJECTS_SYSTEM_URL, else
	// https://system.qits.<QITS_DOMAIN>); read only when Owned or the
	// dispatch is owned.
	SystemURL string
	// AgentImageRepo is the desk image's repository
	// (QITS_PROJECTS_AGENT_IMAGE_REPO, default
	// registry.qits.<QITS_DOMAIN>/qits/project-agent).
	AgentImageRepo string
	// AgentImageVersion is the desk image's pinned version: the
	// PROJECT_AGENT_IMAGE build argument of docker/Dockerfile, which
	// qits-maintenance bumps when qits-projects-daemon releases (qits-3926).
	// It is not a setting: QITS_PROJECTS_AGENT_IMAGE_VERSION is retired and
	// only warned about. Empty (tests only), no desk is leased.
	AgentImageVersion string
	// RefinementImageRepo and RefinementImageVersion are the refinement
	// image's pin, which /pins lists (QITS_PROJECTS_REFINEMENT_IMAGE_REPO,
	// default registry.qits.<QITS_DOMAIN>/qits/workspace, and
	// QITS_PROJECTS_REFINEMENT_IMAGE_VERSION).
	RefinementImageRepo    string
	RefinementImageVersion string
	// DaemonAPIToken is the bearer this service presents to a desk daemon
	// (QITS_PROJECTS_DAEMON_API_TOKEN, default qits-projects-daemon).
	DaemonAPIToken string
	// DaemonAPIPort and HooksPort are the daemon's ports
	// (QITS_PROJECTS_DAEMON_API_PORT 13338, QITS_PROJECTS_DAEMON_HOOKS_PORT
	// 13337).
	DaemonAPIPort int
	HooksPort     int
	// ConfigurationPath is where the daemon writes the agent configuration
	// document (QITS_PROJECTS_AGENT_CONFIGURATION_PATH, default
	// /tmp/qits/agent-configuration.json; empty sends no document).
	ConfigurationPath string
	// Timezone, User, Memory, Cpus and PidsLimit shape the container
	// (QITS_PROJECTS_AGENT_TIMEZONE, _USER (default 1000), _MEMORY_LIMIT
	// (2g), _CPUS, _PIDS_LIMIT). OomScoreAdj is 800
	// (QITS_PROJECTS_AGENT_OOM_SCORE_ADJ).
	Timezone    string
	User        string
	Memory      string
	Cpus        string
	PidsLimit   *int64
	OomScoreAdj int
	// GitName and GitEmail are the desk's git identity
	// (QITS_PROJECTS_GIT_NAME, default qits; QITS_PROJECTS_GIT_EMAIL,
	// default qits@local).
	GitName  string
	GitEmail string
	// TrustAnchors is the PEM the desk trusts beyond the system roots
	// (QITS_TRUST_ANCHORS); it never enters the spec's hash.
	TrustAnchors string
	// IdleTimeout is how long a desk, a named agent or a refinement room
	// stays wanted after its last use (QITS_PROJECTS_AGENT_IDLE_TIMEOUT,
	// default 4h). Zero or less there disables the idle rule: it is kept
	// as Never. Unset (0) here is the default; read it through Recent.
	IdleTimeout time.Duration
	// QuietWindow is how long a running desk must have been quiet before
	// a changed spec rolls it unasked (QITS_PROJECTS_AGENT_STALE_QUIET_WINDOW,
	// default 30m). Zero or less there is Never: such a desk rolls only
	// when asked. Unset (0) here is the default.
	QuietWindow time.Duration
	// SweepInterval is how often the keeper runs, when Owned
	// (QITS_PROJECTS_DESK_SWEEP_INTERVAL, default 1m).
	SweepInterval time.Duration
	// TriggerWindow is how long a desk trigger window collects
	// (QITS_PROJECTS_DESK_TRIGGERS_WINDOW, default 15m); TriggerSweepInterval
	// how often the trigger sweep runs, when Owned (_SWEEP_INTERVAL, 30s);
	// TriggerGiveUp how long a closed window may stay owed (_GIVE_UP, 4h);
	// TriggerConfirmWithin how long a typed window may wait for its turn
	// (_CONFIRM_WITHIN, 60s).
	TriggerWindow        time.Duration
	TriggerSweepInterval time.Duration
	TriggerGiveUp        time.Duration
	TriggerConfirmWithin time.Duration
}

// Load reads the configuration from the environment. It refuses when a
// required setting is missing, naming every missing one.
func Load() (Config, error) {
	var missing []string
	for _, name := range Required {
		if strings.TrimSpace(os.Getenv(name)) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required settings: %s", strings.Join(missing, ", "))
	}
	c := Config{Addr: get("QITS_HTTP_ADDR", ":8080"), TLSAddr: get("QITS_HTTPS_ADDR", ":443"),
		Domain: strings.TrimSpace(os.Getenv("QITS_DOMAIN"))}
	var err error
	if c.Ingress.TLS, err = boolean("QITS_INGRESS_TLS_ENABLED", true); err != nil {
		return Config{}, err
	}
	if c.Ingress.Gate, err = boolean("QITS_INGRESS_AUTH_ENABLED", true); err != nil {
		return Config{}, err
	}
	if c.Ingress.CORS, err = boolean("QITS_INGRESS_CORS_ENABLED", true); err != nil {
		return Config{}, err
	}
	if c.DBRetryDeadline, err = duration("QITS_PROJECTS_DB_RETRY_DEADLINE", 15*time.Second); err != nil {
		return Config{}, err
	}
	c.EventPrefix = ShadowPrefix
	if v, set := os.LookupEnv("QITS_EVENTSTREAM_NAME_PREFIX"); set {
		c.EventPrefix = strings.TrimSpace(v)
	}
	if err := CheckPrefix(c.EventPrefix); err != nil {
		return Config{}, fmt.Errorf("QITS_EVENTSTREAM_NAME_PREFIX: %w", err)
	}
	if c.GithostURL, err = origin("QITS_PROJECTS_GITHOST_URL", "githost", c.Domain); err != nil {
		return Config{}, err
	}
	if c.WorkspacesURL, err = origin("QITS_PROJECTS_WORKSPACES_URL", "workspaces", c.Domain); err != nil {
		return Config{}, err
	}
	if c.ReleaseURL, err = origin("QITS_PROJECTS_RELEASE_URL", "release", c.Domain); err != nil {
		return Config{}, err
	}
	c.JavaProjectsURL = strings.TrimRight(strings.TrimSpace(os.Getenv("QITS_PROJECTS_JAVA_URL")), "/")
	for _, name := range strings.Split(os.Getenv("QITS_PROJECTS_RESERVED_SLUGS"), ",") {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			c.ReservedEnvironments = append(c.ReservedEnvironments, name)
		}
	}
	if c.DispatchOwned, err = flag("QITS_PROJECTS_DISPATCH_OWNED"); err != nil {
		return Config{}, err
	}
	if c.Desk, err = loadDesk(c.Domain, c.DispatchOwned); err != nil {
		return Config{}, err
	}
	return c, nil
}

// loadDesk reads the desk's settings; qits-system's origin only when the
// desks or the dispatch are owned (the dispatch reads its capacity).
func loadDesk(domain string, dispatchOwned bool) (Desk, error) {
	d := Desk{
		AgentImageRepo:         get("QITS_PROJECTS_AGENT_IMAGE_REPO", "registry.qits."+domain+"/qits/project-agent"),
		RefinementImageRepo:    get("QITS_PROJECTS_REFINEMENT_IMAGE_REPO", "registry.qits."+domain+"/qits/workspace"),
		RefinementImageVersion: get("QITS_PROJECTS_REFINEMENT_IMAGE_VERSION", ""),
		DaemonAPIToken:         get("QITS_PROJECTS_DAEMON_API_TOKEN", "qits-projects-daemon"),
		Timezone:               get("QITS_PROJECTS_AGENT_TIMEZONE", ""),
		User:                   get("QITS_PROJECTS_AGENT_USER", "1000"),
		Memory:                 get("QITS_PROJECTS_AGENT_MEMORY_LIMIT", "2g"),
		Cpus:                   get("QITS_PROJECTS_AGENT_CPUS", ""),
		GitName:                get("QITS_PROJECTS_GIT_NAME", "qits"),
		GitEmail:               get("QITS_PROJECTS_GIT_EMAIL", "qits@local"),
		TrustAnchors:           strings.TrimSpace(os.Getenv("QITS_TRUST_ANCHORS")),
		ConfigurationPath:      "/tmp/qits/agent-configuration.json",
	}
	if v, set := os.LookupEnv("QITS_PROJECTS_AGENT_CONFIGURATION_PATH"); set {
		d.ConfigurationPath = strings.TrimSpace(v)
	}
	var err error
	if d.AgentImageVersion, err = docker.ProjectAgentVersion(); err != nil {
		return Desk{}, fmt.Errorf("the project-agent image pin: %w", err)
	}
	if v := get(RetiredAgentImageVersion, ""); v != "" && v != d.AgentImageVersion {
		slog.Warn(RetiredAgentImageVersion+" is retired and ignored: the desk image is the pin in docker/Dockerfile; delete the deployment setting",
			"set", v, "pinned", d.AgentImageVersion)
	}
	if d.Owned, err = flag("QITS_PROJECTS_DESKS_OWNED"); err != nil {
		return Desk{}, err
	}
	for _, n := range []struct {
		name string
		into *int
		def  int
	}{{"QITS_PROJECTS_DAEMON_API_PORT", &d.DaemonAPIPort, 13338}, {"QITS_PROJECTS_DAEMON_HOOKS_PORT", &d.HooksPort, 13337},
		{"QITS_PROJECTS_AGENT_OOM_SCORE_ADJ", &d.OomScoreAdj, 800}} {
		if *n.into, err = number(n.name, n.def); err != nil {
			return Desk{}, err
		}
	}
	if d.DaemonAPIPort < 1 || d.DaemonAPIPort > 65535 || d.HooksPort < 1 || d.HooksPort > 65535 {
		return Desk{}, fmt.Errorf("QITS_PROJECTS_DAEMON_API_PORT and QITS_PROJECTS_DAEMON_HOOKS_PORT are ports: 1 to 65535")
	}
	if v := get("QITS_PROJECTS_AGENT_PIDS_LIMIT", ""); v != "" {
		pids, err := strconv.ParseInt(v, 10, 64)
		if err != nil || pids < 1 {
			return Desk{}, fmt.Errorf("QITS_PROJECTS_AGENT_PIDS_LIMIT: %q is not a positive number", v)
		}
		d.PidsLimit = &pids
	}
	if d.IdleTimeout, err = switchable("QITS_PROJECTS_AGENT_IDLE_TIMEOUT", DefaultIdleTimeout); err != nil {
		return Desk{}, err
	}
	if d.QuietWindow, err = switchable("QITS_PROJECTS_AGENT_STALE_QUIET_WINDOW", DefaultQuietWindow); err != nil {
		return Desk{}, err
	}
	if d.SweepInterval, err = duration("QITS_PROJECTS_DESK_SWEEP_INTERVAL", time.Minute); err != nil {
		return Desk{}, err
	}
	for _, n := range []struct {
		name string
		into *time.Duration
		def  time.Duration
	}{{"QITS_PROJECTS_DESK_TRIGGERS_WINDOW", &d.TriggerWindow, 15 * time.Minute},
		{"QITS_PROJECTS_DESK_TRIGGERS_SWEEP_INTERVAL", &d.TriggerSweepInterval, 30 * time.Second},
		{"QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP", &d.TriggerGiveUp, 4 * time.Hour},
		{"QITS_PROJECTS_DESK_TRIGGERS_CONFIRM_WITHIN", &d.TriggerConfirmWithin, 60 * time.Second}} {
		if *n.into, err = duration(n.name, n.def); err != nil {
			return Desk{}, err
		}
	}
	if d.Owned || dispatchOwned {
		if d.SystemURL, err = origin("QITS_PROJECTS_SYSTEM_URL", "system", domain); err != nil {
			return Desk{}, err
		}
	}
	return d, nil
}

// flag is a boolean setting: true or false, default false.
func flag(name string) (bool, error) {
	switch strings.ToLower(get(name, "false")) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("%s: %q is neither true nor false", name, os.Getenv(name))
}

func boolean(name string, def bool) (bool, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def, fmt.Errorf("%s: %q is neither true nor false", name, v)
	}
	return b, nil
}

// number is an integer setting.
func number(name string, def int) (int, error) {
	v := get(name, "")
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a number", name, v)
	}
	return n, nil
}

// prefixRule is the event-name rule of the Java event selections.
var prefixRule = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]*$`)

// CheckPrefix says what is wrong with an event name prefix, or nil.
func CheckPrefix(prefix string) error {
	if prefix != "" && !prefixRule.MatchString(prefix) {
		return fmt.Errorf("a name prefix is a letter, then letters, digits, '_', '-' or '.': %q", prefix)
	}
	return nil
}

// origin is the setting's value, else https://<app>.qits.<domain>.
func origin(name, app, domain string) (string, error) {
	if v := get(name, ""); v != "" {
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.User != nil {
			return "", fmt.Errorf("%s: %q is not an http(s) origin", name, v)
		}
		return strings.TrimRight(v, "/"), nil
	}
	if domain == "" {
		return "", fmt.Errorf("missing required settings: %s (or QITS_DOMAIN)", name)
	}
	return "https://" + app + ".qits." + domain, nil
}

func get(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

// Never is a duration setting of zero or less: the rule it sets is off.
const Never time.Duration = -1

// The defaults of IdleTimeout and QuietWindow.
const (
	DefaultIdleTimeout = 4 * time.Hour
	DefaultQuietWindow = 30 * time.Minute
)

// switchable is a duration setting whose zero or less is Never.
func switchable(name string, def time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(strings.TrimPrefix(strings.ToLower(v), "pt"))
	if err != nil {
		return def, fmt.Errorf("%s: %q is not a duration such as 4h, or 0 to turn it off", name, v)
	}
	if d <= 0 {
		return Never, nil
	}
	return d, nil
}

// orDefault is d, def when it is unset, 0 when it is Never.
func orDefault(d, def time.Duration) time.Duration {
	switch {
	case d == 0:
		return def
	case d < 0:
		return 0
	}
	return d
}

// Idle is the idle timeout; 0 when the idle rule is off.
func (d Desk) Idle() time.Duration { return orDefault(d.IdleTimeout, DefaultIdleTimeout) }

// Quiet is the quiet window; 0 when no desk is ever quiet.
func (d Desk) Quiet() time.Duration { return orDefault(d.QuietWindow, DefaultQuietWindow) }

// Recent: t is set and within the idle timeout, or the idle rule is off.
func (d Desk) Recent(t *time.Time, now time.Time) bool {
	idle := d.Idle()
	return t != nil && (idle == 0 || now.Sub(*t) < idle)
}

// IdleFloor is the oldest use that still counts: the epoch when the idle
// rule is off.
func (d Desk) IdleFloor(now time.Time) time.Time {
	if idle := d.Idle(); idle > 0 {
		return now.Add(-idle)
	}
	return time.Unix(0, 0).UTC()
}

func duration(name string, def time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def, nil
	}
	// Quarkus spells durations 15S or PT15S.
	d, err := time.ParseDuration(strings.TrimPrefix(strings.ToLower(v), "pt"))
	if err != nil || d <= 0 {
		return def, fmt.Errorf("%s: %q is not a positive duration such as 15s or 1m", name, v)
	}
	return d, nil
}
