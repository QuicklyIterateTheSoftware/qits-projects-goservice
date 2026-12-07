// Package config reads the service's settings from the environment.
package config

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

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
	// Domain is the platform's domain (QITS_DOMAIN). The guide writes it as
	// "<domain>"; empty leaves the placeholder.
	Domain string
	// ReservedEnvironments are the platform's environment names, which no
	// project slug may take (QITS_PROJECTS_RESERVED_SLUGS, comma-separated).
	ReservedEnvironments []string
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
	c := Config{Addr: get("QITS_HTTP_ADDR", ":8080"), Domain: strings.TrimSpace(os.Getenv("QITS_DOMAIN"))}
	var err error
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
	for _, name := range strings.Split(os.Getenv("QITS_PROJECTS_RESERVED_SLUGS"), ",") {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			c.ReservedEnvironments = append(c.ReservedEnvironments, name)
		}
	}
	return c, nil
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
