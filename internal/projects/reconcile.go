package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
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
	// NewConversationSeconds is how old the desk's conversation gets before it is replaced; nil for never.
	NewConversationSeconds *int64
	FeatureFreeze          *int32
	StandingAgents         []StandingAgent
	Names                  []events.NameSource
	// Workers are the platform's workers; nil when the file does not name them.
	Workers *config.Workers
}

const defaultStandingAgentSurface = "project.agent"

var standingAgentNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// What a name source may say (qits-4993): an application's name is a DNS
// label, and a path is absolute, with neither host, query nor fragment.
var (
	applicationPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	sourcePathPattern  = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)
)

// DefaultConfig is an absent or empty project.yml.
var DefaultConfig = Config{SupportsEnvironments: true, FrontDeskLifecycle: apigen.FrontDeskLifecycleOnDemand.String()}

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
		var err error
		if c.NewConversationSeconds, err = newConversationOf(desk["new_conversation_every"]); err != nil {
			return Config{}, err
		}
		if d, ok := desk["delivery"]; ok && d != nil {
			loop, ok := d.(map[string]any)
			if !ok {
				return Config{}, fmt.Errorf("Expected a mapping at 'front_desk.delivery' in %s, got: %T", ConfigPath, d)
			}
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
	if w, ok := m["workers"]; ok && w != nil {
		workers, err := workersOf(w)
		if err != nil {
			return Config{}, err
		}
		c.Workers = workers
	}
	if a, ok := m["agents"]; ok && a != nil {
		agents, err := standingAgentsOf(a)
		if err != nil {
			return Config{}, err
		}
		c.StandingAgents = agents
	}
	if n, ok := m["names"]; ok && n != nil {
		names, err := nameSourcesOf(n)
		if err != nil {
			return Config{}, err
		}
		c.Names = names
	}
	return c, nil
}

// nameSourcesOf reads the project's name sources in their order. One
// application may be listed with several paths, but not twice with the same.
func nameSourcesOf(v any) ([]events.NameSource, error) {
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("Expected a list at 'names' in %s, got: %T", ConfigPath, v)
	}
	out := make([]events.NameSource, 0, len(list))
	for i, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Expected a mapping at 'names[%d]' in %s, got: %T", i, ConfigPath, item)
		}
		application, _ := entry["application"].(string)
		if !applicationPattern.MatchString(application) {
			return nil, fmt.Errorf("Expected an application name matching %s at 'names[%d].application' in %s, got: %v",
				applicationPattern, i, ConfigPath, entry["application"])
		}
		path, _ := entry["path"].(string)
		if !sourcePathPattern.MatchString(path) || slices.ContainsFunc(strings.Split(path, "/"),
			func(segment string) bool { return segment == "." || segment == ".." }) {
			return nil, fmt.Errorf("Expected an absolute path such as /deployments/api/names at 'names[%d].path' in %s, got: %v",
				i, ConfigPath, entry["path"])
		}
		source := events.NameSource{Application: application, Path: path}
		if slices.Contains(out, source) {
			return nil, fmt.Errorf("Duplicate name source %s %s at 'names[%d]' in %s", application, path, i, ConfigPath)
		}
		out = append(out, source)
	}
	return out, nil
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

// newConversationOf reads front_desk.new_conversation_every (qits-5513), a
// duration such as 24h; nil when it is absent or 0, which is off.
func newConversationOf(v any) (*int64, error) {
	if v == nil || v == 0 {
		return nil, nil
	}
	s, _ := v.(string)
	d, err := time.ParseDuration(s)
	if err != nil || d != 0 && d < time.Hour {
		return nil, fmt.Errorf("Expected a duration of at least 1h such as 24h (0 turns it off) at 'front_desk.new_conversation_every' in %s, got: %v", ConfigPath, v)
	}
	if d == 0 {
		return nil, nil
	}
	seconds := int64(d / time.Second)
	return &seconds, nil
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
	noRegistrar = "No ProjectDomainRegistrar is wired in this deployment, so no record was registered."
	noRecord    = "This project stores no dns record, so there is no domain to register."
	maxDetail   = 200
)

// The shapes of the API, as docs/openapi.yml has them.
type (
	Reconciliation = apigen.Response3
)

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
		return Reconciliation{Domain: apigen.DomainOutcomeNotConfigured, DomainDetail: brief(noRecord)}
	}
	if s.D.Registrar == nil {
		return Reconciliation{Domain: apigen.DomainOutcomeFailed, DomainDetail: brief(noRegistrar)}
	}
	outcome, detail, err := s.D.Registrar.RegisterNow(ctx, p.ID, p.Slug, *p.DnsDomain, deref(p.DnsType), deref(p.DnsValue))
	switch {
	case err != nil:
		return Reconciliation{Domain: apigen.DomainOutcomeFailed, DomainDetail: brief(err.Error())}
	case outcome == "":
		return Reconciliation{Domain: apigen.DomainOutcomeFailed, DomainDetail: brief("The registrar answered with no outcome.")}
	}
	return Reconciliation{Domain: enum.Of(apigen.ParseDomainOutcome, outcome), DomainDetail: brief(detail)}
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

// configTurn lets one reader at a time compare a project.yml with the stored
// configuration: the reconcile, the boot pass, the wrapper's pushes and a
// create may meet, and the one that read the older file must not store last.
var configTurn sync.Mutex

// reassertConfig reads the wrapper's project.yml, stores what moved and
// announces ProjectChanged with the stored values. A project whose wrapper
// the githost does not know is left alone; a file that will not parse keeps
// the stored values, and those are restated.
func (s Service) reassertConfig(ctx context.Context, p store.Project) error {
	wrapper, ok, err := s.wrapper(ctx, p)
	if err != nil || !ok {
		return err
	}
	return s.assertConfig(ctx, p.ID, wrapper.Main(), true)
}

// assertConfig is reassertConfig of a wrapper that is known to be there, with
// this main branch. Without restate, a configuration that did not move is not
// announced.
func (s Service) assertConfig(ctx context.Context, projectID, branch string, restate bool) error {
	read, err := func() (configRead, error) {
		configTurn.Lock()
		defer configTurn.Unlock()
		read, err := s.readConfig(ctx, projectID, branch)
		if err != nil || !read.moved && !restate {
			return read, err
		}
		now, p := s.D.Clock(), read.project
		s.D.Publisher().Publish(ctx, events.NameProjectChanged, now, events.ProjectChanged{
			ProjectID: p.ID, Slug: p.Slug, ProjectName: p.Name, SupportsEnvironments: p.SupportsEnvironments,
			FrontDeskLifecycle: p.FrontDeskLifecycle, Names: decodeNames(p.NameSources), ChangedAt: events.Instant(now),
		})
		return read, nil
	}()
	if err != nil {
		return err
	}
	if read.deskMoved {
		// The desk follows its lifecycle and delivery (Java FrontDeskHooks).
		s.D.Desks().ProjectChanged(ctx, projectID)
	}
	return nil
}

// configRead is a project after its project.yml was read: its row, whether
// that moved, and whether what its desk follows did.
type configRead struct {
	project          store.Project
	moved, deskMoved bool
}

// readConfig reads project.yml on branch of the project's wrapper and stores
// what moved. A file that does not parse is a warning and moves nothing. The
// caller holds configTurn.
func (s Service) readConfig(ctx context.Context, projectID, branch string) (configRead, error) {
	p, err := s.Get(ctx, projectID)
	if err != nil {
		return configRead{}, err
	}
	// Only a file the githost names as missing is the default configuration; a
	// failed read, or a wrapper it does not find, keeps the stored one, and the
	// caller asks again.
	content, err := s.D.Githost.File(ctx, p.Slug, githost.WrapperName(p.Slug), branch, ConfigPath)
	if errors.Is(err, githost.ErrNotFound) {
		content, err = "", nil
	}
	if err != nil {
		return configRead{}, err
	}
	cfg, err := ParseConfig(content)
	if err != nil {
		s.D.Log.Warn("project.yml in the wrapper does not parse; the stored configuration stays", "project", p.ID, "error", err)
		return configRead{project: p}, nil
	}
	if p.Slug != caller.PlatformProject && (cfg.DeliveryEnabled || cfg.DeliveryStartRefined || len(cfg.DeliveryApproves) > 0) {
		// The platform has one delivery desk, its own project's, which serves
		// every project (qits-5058): another project's setting starts none and
		// gives nobody a right.
		s.D.Log.Warn("front_desk.delivery of project.yml is ignored: the platform's one delivery desk is that of project "+
			caller.PlatformProject+", and it serves this project too", "project", p.ID, "slug", p.Slug)
		cfg.DeliveryEnabled, cfg.DeliveryStartRefined, cfg.DeliveryApproves = false, false, nil
	}
	if onDemand := apigen.FrontDeskLifecycleOnDemand.String(); p.Slug != caller.PlatformProject && cfg.FrontDeskLifecycle != onDemand {
		// That desk is kept or not by its own project's setting (qits-5404).
		s.D.Log.Warn("front_desk.lifecycle of project.yml is ignored: the platform's one front desk is that of project "+
			caller.PlatformProject+", and it serves this project too", "project", p.ID, "slug", p.Slug)
		cfg.FrontDeskLifecycle = onDemand
	}
	if p.Slug != caller.PlatformProject && cfg.NewConversationSeconds != nil {
		s.D.Log.Warn("front_desk.new_conversation_every of project.yml is ignored: the platform's one front desk is that of project "+
			caller.PlatformProject+", and it serves this project too", "project", p.ID, "slug", p.Slug)
		cfg.NewConversationSeconds = nil
	}
	if err := s.keepWorkers(ctx, p, cfg.Workers); err != nil {
		return configRead{}, err
	}
	if !moved(p, cfg) {
		return configRead{project: p}, nil
	}
	enabledAt := p.DeliveryEnabledAt
	if cfg.DeliveryEnabled && !p.DeliveryEnabled {
		now := s.D.Clock()
		enabledAt = &now
	}
	approves := cfg.DeliveryApproves
	if approves == nil {
		approves = []string{}
	}
	agentsJSON, err := json.Marshal(nonNilAgents(cfg.StandingAgents))
	if err != nil {
		return configRead{}, err
	}
	namesJSON, err := json.Marshal(append([]events.NameSource{}, cfg.Names...))
	if err != nil {
		return configRead{}, err
	}
	if err := store.New(s.D.DB).SetProjectConfig(ctx, store.SetProjectConfigParams{
		ID: p.ID, SupportsEnvironments: cfg.SupportsEnvironments, FrontDeskLifecycle: cfg.FrontDeskLifecycle,
		DeliveryEnabled: cfg.DeliveryEnabled, DeliveryEnabledAt: enabledAt, DeliveryStartRefined: cfg.DeliveryStartRefined,
		DeliveryApproves: approves, ReleaseFeatureFreeze: cfg.FeatureFreeze, StandingAgents: agentsJSON, NameSources: namesJSON,
		NewConversationSeconds: cfg.NewConversationSeconds,
	}); err != nil {
		return configRead{}, err
	}
	deskMoved := p.FrontDeskLifecycle != cfg.FrontDeskLifecycle || p.DeliveryEnabled != cfg.DeliveryEnabled
	// The row as stored. It is not read again: a failure here would lose the
	// announcement, since the next read finds nothing moved.
	p.SupportsEnvironments, p.FrontDeskLifecycle, p.DeliveryEnabled = cfg.SupportsEnvironments, cfg.FrontDeskLifecycle, cfg.DeliveryEnabled
	p.DeliveryEnabledAt, p.DeliveryStartRefined, p.DeliveryApproves = enabledAt, cfg.DeliveryStartRefined, approves
	p.ReleaseFeatureFreeze, p.StandingAgents, p.NameSources = cfg.FeatureFreeze, agentsJSON, namesJSON
	p.NewConversationSeconds = cfg.NewConversationSeconds
	return configRead{project: p, moved: true, deskMoved: deskMoved}, nil
}

// workersOf reads the workers of project.yml (qits-5422).
func workersOf(v any) (*config.Workers, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Expected a mapping at 'workers' in %s, got: %T", ConfigPath, v)
	}
	w := config.DefaultWorkers
	for key, into := range map[string]*int{"open": &w.Open, "per_worker": &w.PerWorker} {
		if v, ok := m[key]; ok && v != nil {
			n, ok := v.(int)
			if !ok || n < 1 || n > 50 {
				return nil, fmt.Errorf("Expected an integer from 1 to 50 at 'workers.%s' in %s, got: %v", key, ConfigPath, v)
			}
			*into = n
		}
	}
	if v, ok := m["start_at"]; ok && v != nil {
		s, _ := v.(string)
		if s != lifecycle.Reported && s != lifecycle.ReadyForDev {
			return nil, fmt.Errorf("Expected REPORTED or READY_FOR_DEV at 'workers.start_at' in %s, got: %v", ConfigPath, v)
		}
		w.StartAt = s
	}
	if v, ok := m["prompt"]; ok && v != nil {
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" || len(s) > 60000 {
			return nil, fmt.Errorf("Expected a text of at most 60000 bytes at 'workers.prompt' in %s", ConfigPath)
		}
		w.Prompt = s
	}
	return &w, nil
}

// keepWorkers stores the platform's workers for the queue. Only the project
// qits sets them: they serve every project.
func (s Service) keepWorkers(ctx context.Context, p store.Project, w *config.Workers) error {
	if p.Slug != caller.PlatformProject {
		if w != nil {
			s.D.Log.Warn("workers of project.yml is ignored: the platform's workers are set in that of project "+
				caller.PlatformProject+", and they serve this project too", "project", p.ID, "slug", p.Slug)
		}
		return nil
	}
	var raw []byte
	if w != nil {
		var err error
		if raw, err = json.Marshal(w); err != nil {
			return err
		}
	}
	_, err := store.New(s.D.DB).SetQueueSettings(ctx, raw)
	return err
}

// decodeNames are the stored name sources; nil when none were ever read.
func decodeNames(raw []byte) []events.NameSource {
	var out []events.NameSource
	if len(raw) == 0 || json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func nonNilAgents(in []StandingAgent) []StandingAgent {
	if in == nil {
		return []StandingAgent{}
	}
	return in
}

func equal(a, b *int64) bool { return a == b || a != nil && b != nil && *a == *b }

func moved(p store.Project, c Config) bool {
	freezeMoved := (p.ReleaseFeatureFreeze == nil) != (c.FeatureFreeze == nil) ||
		(p.ReleaseFeatureFreeze != nil && *p.ReleaseFeatureFreeze != *c.FeatureFreeze)
	return p.SupportsEnvironments != c.SupportsEnvironments || p.FrontDeskLifecycle != c.FrontDeskLifecycle ||
		p.DeliveryEnabled != c.DeliveryEnabled || p.DeliveryStartRefined != c.DeliveryStartRefined ||
		!slices.Equal(sortedCopy(p.DeliveryApproves), sortedCopy(c.DeliveryApproves)) || freezeMoved ||
		!equal(p.NewConversationSeconds, c.NewConversationSeconds) ||
		!slices.Equal(decodeStandingAgents(p.StandingAgents), nonNilAgents(c.StandingAgents)) ||
		decodeNames(p.NameSources) == nil || !slices.Equal(decodeNames(p.NameSources), c.Names)
}

// wrapper is the project's wrapper repository as the githost knows it.
func (s Service) wrapper(ctx context.Context, p store.Project) (githost.Repository, bool, error) {
	repos, err := s.D.Githost.ProjectRepositories(ctx, p.Slug)
	if err != nil {
		return githost.Repository{}, false, err
	}
	return githost.Wrapper(repos, p.Slug)
}
