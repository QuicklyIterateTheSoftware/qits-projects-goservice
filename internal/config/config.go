// Package config reads the service's settings from the environment.
package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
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
	// DeploymentsURL is qits-deployments' origin (QITS_PROJECTS_DEPLOYMENTS_URL,
	// else https://deployments.qits.<QITS_DOMAIN>). Without either the start
	// stops.
	DeploymentsURL string
	// SystemURL is qits-system's origin (QITS_PROJECTS_SYSTEM_URL, else
	// https://system.qits.<QITS_DOMAIN>). Without either the start stops.
	SystemURL string
	// PublicURL is this service's own public origin, which the URLs of
	// the image store and of a dossier's figures name (QITS_PROJECTS_PUBLIC_URL, else
	// https://projects.qits.<QITS_DOMAIN>). Without either the start stops.
	PublicURL string
	// NodesURL is the nodes control service's origin
	// (QITS_PROJECTS_NODES_URL, else https://nodes.<QITS_DOMAIN>). Without
	// either it is "": the service is not asked, and the start goes on.
	NodesURL string
	// Domain is the platform's domain (QITS_DOMAIN). The guide writes it as
	// "<domain>"; empty leaves the placeholder.
	Domain string
	// Desk is how this service runs the platform's front desk.
	Desk Desk
	// OrphanSweepInterval is how often the sweep looks for work whose holder
	// is gone (QITS_PROJECTS_ORPHANED_WORK_SWEEP_INTERVAL, default 5m).
	OrphanSweepInterval time.Duration
	// Queue: the platform keeps work items in work with its workers (qits-5422)
	// (QITS_PROJECTS_QUEUE: off, dry or on; default off).
	Queue QueueMode
}

// QueueMode is what the queue does: nothing (QueueOff, and ""), say what it
// would do (QueueDry), or do it (QueueOn).
type QueueMode string

// The queue modes.
const (
	QueueOff QueueMode = "off"
	QueueDry QueueMode = "dry"
	QueueOn  QueueMode = "on"
)

// Workers are the platform's workers as project.yml of the project qits sets
// them. A value it leaves out is that of DefaultWorkers.
type Workers struct {
	// Open is how many items are kept in work, PerWorker how many one worker
	// gets by itself.
	Open      int `json:"open"`
	PerWorker int `json:"perWorker"`
	// StartAt is the first status at which an item is given out.
	StartAt string `json:"startAt"`
	// Prompt is what a new worker is told at its start.
	Prompt string `json:"prompt"`
}

// DefaultWorkers are the owner's numbers (qits-5410).
var DefaultWorkers = Workers{Open: 10, PerWorker: 10, StartAt: "REPORTED",
	Prompt: "You are a worker of the platform. Work on the items that are assigned to you, in any project, one phase after the other. " +
		"Read `qits help guide` first. When an item cannot go on, state in its needs what it waits for, write on it where the work stands, and give it back."}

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

// Desk is the front desk's settings (Java qits.projects.agent-* and
// front-desk.*).
type Desk struct {
	// AgentImageRepo is the desk image's repository
	// (QITS_PROJECTS_AGENT_IMAGE_REPO, default
	// registry.qits.<QITS_DOMAIN>/qits/workspace).
	AgentImageRepo string
	// AgentImageVersion is a pinned version of the image, which /pins lists
	// so that no garbage collection takes it: nothing is launched from it any
	// more, qits-workspaces pins what it launches (qits-4854). It is the
	// PROJECT_AGENT_IMAGE build argument of docker/Dockerfile, which
	// qits-maintenance bumps when qits-workspace-godaemon releases (qits-3926).
	// It is not a setting: QITS_PROJECTS_AGENT_IMAGE_VERSION is retired and
	// only warned about.
	AgentImageVersion string
	// RefinementImageRepo and RefinementImageVersion are the refinement
	// image's pin, which /pins lists (QITS_PROJECTS_REFINEMENT_IMAGE_REPO,
	// default registry.qits.<QITS_DOMAIN>/qits/workspace, and
	// QITS_PROJECTS_REFINEMENT_IMAGE_VERSION).
	RefinementImageRepo    string
	RefinementImageVersion string
	// IdleTimeout is how long a desk, a named agent or a refinement room
	// stays wanted after its last use (QITS_PROJECTS_AGENT_IDLE_TIMEOUT,
	// default 4h). Zero or less there disables the idle rule: it is kept
	// as Never. Unset (0) here is the default; read it through Recent.
	IdleTimeout time.Duration
	// UIBuilderIdleTimeout is how long the UI builder runs on after its last
	// use (QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT, default 1h). Never and 0 are
	// as in IdleTimeout; read it through UIBuilderIdle.
	UIBuilderIdleTimeout time.Duration
	// SweepInterval is how often the keeper runs
	// (QITS_PROJECTS_DESK_SWEEP_INTERVAL, default 1m).
	SweepInterval time.Duration
	// TriggerSweepInterval is how often the trigger sweep looks for what a lost
	// signal left (QITS_PROJECTS_DESK_TRIGGERS_SWEEP_INTERVAL, default 30s);
	// TriggerGiveUp how long the desk may refuse a message (_GIVE_UP, 4h);
	// TriggerConfirmWithin how long a desk that shows no turn after a message
	// holds the next one up
	// (_CONFIRM_WITHIN, 60s); TriggerIdleWithin how long a desk that sits idle
	// may leave a message untaken before it counts as undelivered (_IDLE_WITHIN, 3m).
	TriggerSweepInterval time.Duration
	TriggerGiveUp        time.Duration
	TriggerConfirmWithin time.Duration
	TriggerIdleWithin    time.Duration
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
	if c.GithostURL, err = origin("QITS_PROJECTS_GITHOST_URL", "githost", c.Domain); err != nil {
		return Config{}, err
	}
	if c.WorkspacesURL, err = origin("QITS_PROJECTS_WORKSPACES_URL", "workspaces", c.Domain); err != nil {
		return Config{}, err
	}
	if c.ReleaseURL, err = origin("QITS_PROJECTS_RELEASE_URL", "release", c.Domain); err != nil {
		return Config{}, err
	}
	if c.DeploymentsURL, err = origin("QITS_PROJECTS_DEPLOYMENTS_URL", "deployments", c.Domain); err != nil {
		return Config{}, err
	}
	if c.SystemURL, err = origin("QITS_PROJECTS_SYSTEM_URL", "system", c.Domain); err != nil {
		return Config{}, err
	}
	if c.PublicURL, err = origin("QITS_PROJECTS_PUBLIC_URL", "projects", c.Domain); err != nil {
		return Config{}, err
	}
	if c.NodesURL, err = nodesOrigin(c.Domain); err != nil {
		return Config{}, err
	}
	if c.OrphanSweepInterval, err = duration("QITS_PROJECTS_ORPHANED_WORK_SWEEP_INTERVAL", 5*time.Minute); err != nil {
		return Config{}, err
	}
	switch c.Queue = QueueMode(strings.ToLower(get("QITS_PROJECTS_QUEUE", string(QueueOff)))); c.Queue {
	case QueueOff, QueueDry, QueueOn:
	default:
		return Config{}, fmt.Errorf("QITS_PROJECTS_QUEUE: %q is none of off, dry and on", c.Queue)
	}
	if c.Desk, err = loadDesk(c.Domain); err != nil {
		return Config{}, err
	}
	return c, nil
}

// loadDesk reads the desk's settings.
func loadDesk(domain string) (Desk, error) {
	d := Desk{
		AgentImageRepo:         get("QITS_PROJECTS_AGENT_IMAGE_REPO", "registry.qits."+domain+"/qits/workspace"),
		RefinementImageRepo:    get("QITS_PROJECTS_REFINEMENT_IMAGE_REPO", "registry.qits."+domain+"/qits/workspace"),
		RefinementImageVersion: get("QITS_PROJECTS_REFINEMENT_IMAGE_VERSION", ""),
	}
	var err error
	if d.AgentImageVersion, err = docker.ProjectAgentVersion(); err != nil {
		return Desk{}, fmt.Errorf("the project-agent image pin: %w", err)
	}
	if v := get(RetiredAgentImageVersion, ""); v != "" && v != d.AgentImageVersion {
		slog.Warn(RetiredAgentImageVersion+" is retired and ignored: the desk image is the pin in docker/Dockerfile; delete the deployment setting",
			"set", v, "pinned", d.AgentImageVersion)
	}
	if d.IdleTimeout, err = switchable("QITS_PROJECTS_AGENT_IDLE_TIMEOUT", DefaultIdleTimeout); err != nil {
		return Desk{}, err
	}
	if d.UIBuilderIdleTimeout, err = switchable("QITS_PROJECTS_UI_BUILDER_IDLE_TIMEOUT", DefaultUIBuilderIdleTimeout); err != nil {
		return Desk{}, err
	}
	if d.SweepInterval, err = duration("QITS_PROJECTS_DESK_SWEEP_INTERVAL", time.Minute); err != nil {
		return Desk{}, err
	}
	for _, n := range []struct {
		name string
		into *time.Duration
		def  time.Duration
	}{{"QITS_PROJECTS_DESK_TRIGGERS_SWEEP_INTERVAL", &d.TriggerSweepInterval, 30 * time.Second},
		{"QITS_PROJECTS_DESK_TRIGGERS_GIVE_UP", &d.TriggerGiveUp, 4 * time.Hour},
		{"QITS_PROJECTS_DESK_TRIGGERS_CONFIRM_WITHIN", &d.TriggerConfirmWithin, 60 * time.Second},
		{"QITS_PROJECTS_DESK_TRIGGERS_IDLE_WITHIN", &d.TriggerIdleWithin, 3 * time.Minute}} {
		if *n.into, err = duration(n.name, n.def); err != nil {
			return Desk{}, err
		}
	}
	return d, nil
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

// nodesOrigin is the nodes control service's origin; "" without a setting and
// a domain. It has a landing host of its own, not one under qits.<domain>.
func nodesOrigin(domain string) (string, error) {
	const name = "QITS_PROJECTS_NODES_URL"
	switch {
	case get(name, "") != "":
		return origin(name, "", domain)
	case domain == "":
		return "", nil
	}
	return "https://nodes." + domain, nil
}

func get(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

// Never is a duration setting of zero or less: the rule it sets is off.
const Never time.Duration = -1

// DefaultIdleTimeout is IdleTimeout when it is not set.
const DefaultIdleTimeout = 4 * time.Hour

// DefaultUIBuilderIdleTimeout is UIBuilderIdleTimeout when it is not set.
const DefaultUIBuilderIdleTimeout = time.Hour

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

// UIBuilderIdle is the UI builder's idle timeout; 0 when its rule is off.
func (d Desk) UIBuilderIdle() time.Duration {
	return orDefault(d.UIBuilderIdleTimeout, DefaultUIBuilderIdleTimeout)
}

// Recent: t is set and within the idle timeout, or the idle rule is off.
func (d Desk) Recent(t *time.Time, now time.Time) bool {
	idle := d.Idle()
	return t != nil && (idle == 0 || now.Sub(*t) < idle)
}

// RoomReadyFor is how long a refinement room keeps its agent once its item is
// ready for dev, and how long after its last use one that was asked for later
// (qits-5413).
const RoomReadyFor = time.Hour

// RoomGrace is how long after its last use an agent stays when that hour ends
// (qits-5413): nobody is cut off who just opened the room or reads an answer.
const RoomGrace = 10 * time.Minute

// RoomDone: the room's item has been ready for dev for RoomReadyFor.
func (d Desk) RoomDone(readySince *time.Time, now time.Time) bool {
	return readySince != nil && now.Sub(*readySince) >= RoomReadyFor
}

// RoomWanted: the room wants its agent. It was asked for, and that is recent;
// or its item has been ready for its hour and the agent is still up, until the
// desk's keeper finds it no longer in use and forgets that it was asked for.
func (d Desk) RoomWanted(asked, readySince *time.Time, up bool, now time.Time) bool {
	return asked != nil && (d.Recent(asked, now) || up && d.RoomDone(readySince, now))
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
