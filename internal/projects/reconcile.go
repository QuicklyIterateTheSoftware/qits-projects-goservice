package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// ConfigPath is the wrapper's declaration about its project.
const ConfigPath = ".config/qits/project.yml"

// Config is what project.yml declares (Java ProjectConfig); Default is a
// file that declares nothing.
type Config struct {
	SupportsEnvironments bool
	FrontDeskLifecycle   string
	DeliveryEnabled      bool
	DeliveryStartRefined bool
	DeliveryApproves     []string
	FeatureFreeze        *int32
	StandingAgents       []StandingAgent
}

const defaultStandingAgentSurface = "project.agent"

var standingAgentNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// DefaultConfig is an absent or empty project.yml.
var DefaultConfig = Config{SupportsEnvironments: true, FrontDeskLifecycle: lifecycleOnDem}

// Approvable are the approval requirements the desk may satisfy.
var Approvable = []string{"artifact-declarations", "automation", "config-directory", "contract", "manual-review", "no-changes"}

// ParseConfig reads project.yml as Java ProjectConfigParser does. It never
// fails open: a malformed declaration is an error, so a typo cannot re-route
// a project. An unknown key is ignored.
func ParseConfig(content string) (Config, error) {
	if strings.TrimSpace(content) == "" {
		return DefaultConfig, nil
	}
	var root any
	if err := yaml.Unmarshal([]byte(content), &root); err != nil {
		return Config{}, fmt.Errorf("Invalid YAML in %s: %v", ConfigPath, err)
	}
	if root == nil {
		return DefaultConfig, nil
	}
	m, ok := root.(map[string]any)
	if !ok {
		return Config{}, fmt.Errorf("Expected a mapping at the root of %s, got: %T", ConfigPath, root)
	}
	c := DefaultConfig
	if v, ok := m["supports_environments"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return Config{}, fmt.Errorf("Expected a boolean at 'supports_environments' in %s, got: %T", ConfigPath, v)
		}
		c.SupportsEnvironments = b
	}
	if fd, ok := m["front_desk"]; ok && fd != nil {
		desk, ok := fd.(map[string]any)
		if !ok {
			return Config{}, fmt.Errorf("Expected a mapping at 'front_desk' in %s, got: %T", ConfigPath, fd)
		}
		if l, ok := desk["lifecycle"]; ok && l != nil {
			s, _ := l.(string)
			if s != "ALWAYS_ON" && s != "ON_DEMAND" {
				return Config{}, fmt.Errorf("Expected ALWAYS_ON or ON_DEMAND at 'front_desk.lifecycle' in %s, got: %v", ConfigPath, l)
			}
			c.FrontDeskLifecycle = s
		}
		if d, ok := desk["delivery"]; ok && d != nil {
			loop, ok := d.(map[string]any)
			if !ok {
				return Config{}, fmt.Errorf("Expected a mapping at 'front_desk.delivery' in %s, got: %T", ConfigPath, d)
			}
			var err error
			if c.DeliveryEnabled, err = boolAt(loop, "enabled"); err != nil {
				return Config{}, err
			}
			if c.DeliveryStartRefined, err = boolAt(loop, "start_refined"); err != nil {
				return Config{}, err
			}
			if c.DeliveryApproves, err = approvesOf(loop["approves"]); err != nil {
				return Config{}, err
			}
		}
	}
	if rr, ok := m["release_requests"]; ok && rr != nil {
		settings, ok := rr.(map[string]any)
		if !ok {
			return Config{}, fmt.Errorf("Expected a mapping at 'release_requests' in %s, got: %T", ConfigPath, rr)
		}
		if v, ok := settings["feature_freeze"]; ok && v != nil {
			n, ok := v.(int)
			if !ok || n < 0 || n > 20 {
				return Config{}, fmt.Errorf("Expected an integer from 0 to 20 (0 turns the freeze off) at 'release_requests.feature_freeze' in %s, got: %v", ConfigPath, v)
			}
			f := int32(n)
			c.FeatureFreeze = &f
		}
	}
	if a, ok := m["agents"]; ok && a != nil {
		agents, err := standingAgentsOf(a)
		if err != nil {
			return Config{}, err
		}
		c.StandingAgents = agents
	}
	return c, nil
}

func standingAgentsOf(v any) ([]StandingAgent, error) {
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("Expected a list at 'agents' in %s, got: %T", ConfigPath, v)
	}
	out := make([]StandingAgent, 0, len(list))
	seen := make(map[string]bool, len(list))
	for i, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Expected a mapping at 'agents[%d]' in %s, got: %T", i, ConfigPath, item)
		}
		rawName, ok := entry["name"].(string)
		if !ok || !standingAgentNamePattern.MatchString(rawName) {
			return nil, fmt.Errorf("Expected a name matching %s at 'agents[%d].name' in %s, got: %v",
				standingAgentNamePattern.String(), i, ConfigPath, entry["name"])
		}
		if seen[rawName] {
			return nil, fmt.Errorf("Duplicate standing agent name '%s' at 'agents[%d].name' in %s", rawName, i, ConfigPath)
		}
		seen[rawName] = true
		desc := ""
		if d, ok := entry["description"]; ok && d != nil {
			s, ok := d.(string)
			if !ok {
				return nil, fmt.Errorf("Expected a string at 'agents[%d].description' in %s, got: %T", i, ConfigPath, d)
			}
			desc = s
		}
		surface := defaultStandingAgentSurface
		if sf, ok := entry["surface"]; ok && sf != nil {
			s, ok := sf.(string)
			if !ok {
				return nil, fmt.Errorf("Expected a string at 'agents[%d].surface' in %s, got: %T", i, ConfigPath, sf)
			}
			if t := strings.TrimSpace(s); t != "" {
				surface = t
			}
		}
		out = append(out, StandingAgent{Name: rawName, Description: desc, Surface: surface})
	}
	return out, nil
}

func boolAt(loop map[string]any, key string) (bool, error) {
	v, ok := loop[key]
	if !ok || v == nil {
		return false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, invalid(key, "a boolean", v)
	}
	return b, nil
}

func approvesOf(v any) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	expected := "a list of any of " + strings.Join(Approvable, ", ")
	list, ok := v.([]any)
	if !ok {
		return nil, invalid("approves", expected, v)
	}
	var out []string
	for _, e := range list {
		s, ok := e.(string)
		if !ok || !slices.Contains(Approvable, s) {
			return nil, invalid("approves", expected, e)
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out, nil
}

func invalid(key, expected string, got any) error {
	return fmt.Errorf("Expected %s at 'front_desk.delivery.%s' in %s, got: %v", expected, key, ConfigPath, got)
}

// The outcomes of re-asserting a project's dns record (Java
// ProjectReconciliation.DomainOutcome).
const (
	DomainRegistered    = "REGISTERED"
	DomainNotConfigured = "NOT_CONFIGURED"
	DomainFailed        = "FAILED"
	noRegistrar         = "No ProjectDomainRegistrar is wired in this deployment, so no record was registered."
	noRecord            = "This project stores no dns record, so there is no domain to register."
	maxDetail           = 200
)

// Reconciliation is the reconcile's answer.
type Reconciliation struct {
	Domain       string  `json:"domain"`
	DomainDetail *string `json:"domainDetail"`
}

// Reconcile re-asserts a project's dns record through the registrar, then
// its configuration: the wrapper's project.yml is read again, a moved value
// is stored, and ProjectChanged restates the stored values. The second half
// is best effort and not in the answer (Java ProjectReconcileService).
func (s Service) Reconcile(ctx context.Context, id string) (Reconciliation, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return Reconciliation{}, err
	}
	out := s.assertDomain(ctx, p)
	if err := s.reassertConfig(ctx, p); err != nil {
		s.D.Log.Warn("could not re-assert the announced configuration of a project; the next reconcile restates it",
			"project", p.ID, "error", err)
	}
	return out, nil
}

func (s Service) assertDomain(ctx context.Context, p store.Project) Reconciliation {
	if p.DnsDomain == nil {
		return Reconciliation{Domain: DomainNotConfigured, DomainDetail: brief(noRecord)}
	}
	if s.D.Registrar == nil {
		return Reconciliation{Domain: DomainFailed, DomainDetail: brief(noRegistrar)}
	}
	outcome, detail, err := s.D.Registrar.RegisterNow(ctx, p.ID, p.Slug, *p.DnsDomain, deref(p.DnsType), deref(p.DnsValue))
	switch {
	case err != nil:
		return Reconciliation{Domain: DomainFailed, DomainDetail: brief(err.Error())}
	case outcome == "":
		return Reconciliation{Domain: DomainFailed, DomainDetail: brief("The registrar answered with no outcome.")}
	}
	return Reconciliation{Domain: outcome, DomainDetail: brief(detail)}
}

func brief(detail string) *string {
	d := strings.TrimSpace(detail)
	if d == "" {
		return nil
	}
	if r := []rune(d); len(r) > maxDetail {
		d = string(r[:maxDetail]) + "…"
	}
	return &d
}

// reassertConfig reads the wrapper's project.yml, stores what moved and
// announces ProjectChanged with the stored values. A project whose wrapper
// the githost does not know is left alone; a file that will not parse keeps
// the stored values, and those are restated.
func (s Service) reassertConfig(ctx context.Context, p store.Project) error {
	wrapper, ok, err := s.wrapper(ctx, p)
	if err != nil || !ok {
		return err
	}
	// Only a file the githost names as missing is the default configuration; a
	// failed read keeps the stored one, and the caller asks again.
	content, err := s.D.Githost.File(ctx, wrapper.ID, wrapper.Main(), ConfigPath)
	if errors.Is(err, githost.ErrNotFound) {
		content, err = "", nil
	}
	if err != nil {
		return err
	}
	cfg, perr := ParseConfig(content)
	if perr != nil {
		s.D.Log.Warn("project.yml in the wrapper does not parse; the stored configuration stays", "project", p.ID, "error", perr)
	} else if moved(p, cfg) {
		enabledAt := p.DeliveryEnabledAt
		if cfg.DeliveryEnabled && !p.DeliveryEnabled {
			now := s.D.Clock()
			enabledAt = &now
		}
		approves := cfg.DeliveryApproves
		if approves == nil {
			approves = []string{}
		}
		agents := nonNilAgents(cfg.StandingAgents)
		agentsJSON, err := json.Marshal(agents)
		if err != nil {
			return err
		}
		if err := store.New(s.D.DB).SetProjectConfig(ctx, store.SetProjectConfigParams{
			ID: p.ID, SupportsEnvironments: cfg.SupportsEnvironments, FrontDeskLifecycle: cfg.FrontDeskLifecycle,
			DeliveryEnabled: cfg.DeliveryEnabled, DeliveryEnabledAt: enabledAt, DeliveryStartRefined: cfg.DeliveryStartRefined,
			DeliveryApproves: approves, ReleaseFeatureFreeze: cfg.FeatureFreeze, StandingAgents: agentsJSON,
		}); err != nil {
			return err
		}
		deskMoved := p.FrontDeskLifecycle != cfg.FrontDeskLifecycle || p.DeliveryEnabled != cfg.DeliveryEnabled
		p.SupportsEnvironments, p.FrontDeskLifecycle = cfg.SupportsEnvironments, cfg.FrontDeskLifecycle
		if deskMoved {
			// The desk follows its lifecycle and delivery (Java FrontDeskHooks).
			s.D.Desks().ProjectChanged(ctx, p.ID)
		}
	}
	now := s.D.Clock()
	s.D.Publisher().Publish(ctx, events.NameProjectChanged, now, events.ProjectChanged{
		ProjectID: p.ID, Slug: p.Slug, ProjectName: p.Name, SupportsEnvironments: p.SupportsEnvironments,
		FrontDeskLifecycle: p.FrontDeskLifecycle, ChangedAt: events.Instant(now),
	})
	return nil
}

func nonNilAgents(in []StandingAgent) []StandingAgent {
	if in == nil {
		return []StandingAgent{}
	}
	return in
}

func moved(p store.Project, c Config) bool {
	freezeMoved := (p.ReleaseFeatureFreeze == nil) != (c.FeatureFreeze == nil) ||
		(p.ReleaseFeatureFreeze != nil && *p.ReleaseFeatureFreeze != *c.FeatureFreeze)
	return p.SupportsEnvironments != c.SupportsEnvironments || p.FrontDeskLifecycle != c.FrontDeskLifecycle ||
		p.DeliveryEnabled != c.DeliveryEnabled || p.DeliveryStartRefined != c.DeliveryStartRefined ||
		!slices.Equal(sortedCopy(p.DeliveryApproves), sortedCopy(c.DeliveryApproves)) || freezeMoved ||
		!slices.Equal(decodeStandingAgents(p.StandingAgents), nonNilAgents(c.StandingAgents))
}

// wrapper is the project's wrapper repository as the githost knows it: the
// one named <slug>-<slug>.
func (s Service) wrapper(ctx context.Context, p store.Project) (githost.Repository, bool, error) {
	repos, err := s.D.Githost.ProjectRepositories(ctx, p.ID)
	if err != nil {
		return githost.Repository{}, false, err
	}
	name := p.Slug + "-" + p.Slug
	for _, r := range repos {
		if r.Name != nil && *r.Name == name {
			return r, true, nil
		}
	}
	return githost.Repository{}, false, nil
}
