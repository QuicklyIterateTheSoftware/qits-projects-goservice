// Package projects is the project rows and their APIs (qits-3390): create,
// read, list, update and delete, the project-configuration reconcile and the
// project's hint stream. It is the Java ProjectController (without its
// repository routes), ProjectService and ProjectReconcileService.
//
// Repositories are the githost's (epic qits-3368): creating a project asks
// app.Repositories for its wrapper, deleting one asks it to remove them, and
// the reconcile reads the wrapper's .config/qits/project.yml through the
// githost's file API.
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Project is a project on the wire (Java ProjectDto).
type Project struct {
	ID                 string          `json:"id"`
	Name               string          `json:"name"`
	Slug               string          `json:"slug"`
	Description        *string         `json:"description"`
	DNS                *DNS            `json:"dns"`
	FrontDeskLifecycle string          `json:"frontDeskLifecycle"`
	Delivery           *Delivery       `json:"delivery"`
	StandingAgents     []StandingAgent `json:"standingAgents"`
}

// StandingAgent is a long-running agent declared in project.yml.
type StandingAgent struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Surface     string `json:"surface"`
}

// DNS is a project's dns record (Java ProjectDnsRecordDto).
type DNS struct {
	Domain string `json:"domain"`
	Type   string `json:"type"`
	Value  string `json:"value"`
}

// Delivery is the front desk's delivery loop (Java ProjectDeliveryDto).
type Delivery struct {
	Enabled      bool     `json:"enabled"`
	StartRefined bool     `json:"startRefined"`
	Approves     []string `json:"approves"`
}

// Wire is the project row on the wire.
func Wire(p store.Project) Project {
	out := Project{
		ID: p.ID, Name: p.Name, Slug: p.Slug, Description: p.Description,
		FrontDeskLifecycle: p.FrontDeskLifecycle,
		Delivery: &Delivery{
			Enabled: p.DeliveryEnabled, StartRefined: p.DeliveryStartRefined,
			Approves: sortedCopy(p.DeliveryApproves),
		},
		StandingAgents: decodeStandingAgents(p.StandingAgents),
	}
	if p.DnsDomain != nil && p.DnsType != nil && p.DnsValue != nil {
		out.DNS = &DNS{Domain: *p.DnsDomain, Type: *p.DnsType, Value: *p.DnsValue}
	}
	return out
}

func decodeStandingAgents(raw []byte) []StandingAgent {
	if len(raw) == 0 {
		return []StandingAgent{}
	}
	var out []StandingAgent
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return []StandingAgent{}
	}
	return out
}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	slices.Sort(out)
	return out
}

// Service is the project rows.
type Service struct {
	D *app.Deps
}

// NotFound is the Java answer for an unknown project.
func NotFound(id string) error {
	return app.Errorf(http.StatusNotFound, "Project not found: %s", id)
}

// Get reads a project by its id; a 404 when there is none.
func (s Service) Get(ctx context.Context, id string) (store.Project, error) {
	p, err := store.New(s.D.DB).GetProject(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, NotFound(id)
	}
	return p, err
}

// Resolve reads a project by its id or, failing that, its slug. ok is false
// when neither names one.
func (s Service) Resolve(ctx context.Context, idOrSlug string) (store.Project, bool, error) {
	return resolveLocal(ctx, store.New(s.D.DB), idOrSlug)
}

func resolveLocal(ctx context.Context, q *store.Queries, idOrSlug string) (store.Project, bool, error) {
	p, err := q.GetProject(ctx, idOrSlug)
	if err == nil {
		return p, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, false, err
	}
	p, err = q.GetProjectBySlug(ctx, idOrSlug)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, false, nil
	}
	return p, err == nil, err
}

// EnsureAgentConfig makes the project's agent configuration repository, or
// answers the one it has; created says which. The githost owns the rows,
// so the seam decides (app.Repositories.EnsureAgentConfig).
func (s Service) EnsureAgentConfig(ctx context.Context, id string) (app.RepositoryRow, bool, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return app.RepositoryRow{}, false, err
	}
	return s.D.Repositories.EnsureAgentConfig(ctx, p.ID, p.Slug)
}

// requireDeskProject: the delivery desk acts only in its own project (Java
// ProjectController.requireDeskProject). The project is read first, so an
// unknown id is still a 404.
func (s Service) requireDeskProject(ctx context.Context, c deskCaller, id string) error {
	if !c.IsDesk() {
		return nil
	}
	if _, err := s.Get(ctx, id); err != nil {
		return err
	}
	return access.RequireDeskProject(c, id)
}

// requireCallerProject binds every caller that does not reach every project
// (qits:admin, qits:admin-agent, qits:system) to its token's project claim:
// an agent and the desk's coordinator rights as well as the desk (Java
// ProjectController.requireCallerProject, qits-3436). The project is read
// first, so an unknown id is still a 404; another project's, or a token with
// no project claim, is a 403.
func (s Service) requireCallerProject(ctx context.Context, c caller.Caller, id string) error {
	if c.IsPlatformWide() {
		return nil
	}
	if _, err := s.Get(ctx, id); err != nil {
		return err
	}
	return access.RequireCallerProject(c, id)
}

type deskCaller interface {
	IsDesk() bool
	CoversProject(string) bool
}

// CreateRequest is the create body (Java CreateProjectRequest).
type CreateRequest struct {
	Name        *string `json:"name"`
	Slug        *string `json:"slug"`
	Description *string `json:"description"`
	URL         *string `json:"url"`
	DNS         *struct {
		Domain *string `json:"domain"`
		Type   *string `json:"type"`
		Value  *string `json:"value"`
	} `json:"dns"`
}

// CreateResponse is the create answer.
type CreateResponse struct {
	Project Project           `json:"project"`
	Wrapper app.RepositoryRow `json:"wrapper"`
}

// The routes' slug rules (Java ProjectSlug, DnsFqdn, DnsRecordValue).
var (
	slugPattern  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)
	dnsLabel     = `[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?`
	fqdnPattern  = regexp.MustCompile(`^` + dnsLabel + `(?:\.` + dnsLabel + `)+$`)
	nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)
)

const (
	maxSlugLength  = 31
	maxDNSLength   = 253
	dnsTypes       = "A AAAA CNAME"
	lifecycleOnDem = "ON_DEMAND"
)

// Create makes a project and its wrapper, then announces ProjectCreated.
func (s Service) Create(ctx context.Context, req CreateRequest) (CreateResponse, error) {
	if req.Name == nil || strings.TrimSpace(*req.Name) == "" {
		return CreateResponse{}, app.Errorf(http.StatusBadRequest, "name is required")
	}
	if req.DNS == nil {
		return CreateResponse{}, app.Errorf(http.StatusBadRequest, "dns is required")
	}
	if req.DNS.Domain == nil || req.DNS.Type == nil || req.DNS.Value == nil {
		return CreateResponse{}, app.Errorf(http.StatusBadRequest, "dns needs a domain, a type and a value")
	}
	dns := DNS{Domain: *req.DNS.Domain, Type: *req.DNS.Type, Value: *req.DNS.Value}
	if err := validateDNS(dns); err != nil {
		return CreateResponse{}, err
	}
	id := ids.New().String()
	q := store.New(s.D.DB)
	slug, err := s.resolveSlug(ctx, q, *req.Name, deref(req.Slug), id)
	if err != nil {
		return CreateResponse{}, err
	}
	now := s.D.Clock()
	if err := q.InsertProject(ctx, store.InsertProjectParams{
		ID: id, Name: *req.Name, Slug: slug, Description: req.Description,
		DnsDomain: &dns.Domain, DnsType: &dns.Type, DnsValue: &dns.Value, AnnouncedAt: &now,
	}); err != nil {
		return CreateResponse{}, err
	}
	wrapper, err := s.D.Repositories.CreateWrapper(ctx, id, slug, deref(req.URL))
	if err != nil {
		// The project must not outlive a wrapper that could not be made,
		// as the Java create rolls both back together.
		_, _ = q.DeleteProject(context.WithoutCancel(ctx), id)
		return CreateResponse{}, err
	}
	p, err := s.Get(ctx, id)
	if err != nil {
		return CreateResponse{}, err
	}
	if s.D.Registrar != nil && p.DnsDomain != nil {
		// Best effort, as Java: a failed registration never fails the create;
		// the reconcile asserts the record again.
		if _, _, err := s.D.Registrar.RegisterNow(ctx, p.ID, p.Slug, *p.DnsDomain, deref(p.DnsType), deref(p.DnsValue)); err != nil {
			s.D.Log.Warn("could not register the project's dns record", "project", p.ID, "error", err)
		}
	}
	s.D.Publisher().Publish(ctx, events.NameProjectCreated, now, events.ProjectCreated{
		ProjectID: p.ID, Slug: p.Slug, ProjectName: p.Name, SupportsEnvironments: p.SupportsEnvironments,
		CreatedAt: events.Instant(now),
	})
	return CreateResponse{Project: Wire(p), Wrapper: wrapper}, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func validateDNS(dns DNS) error {
	if len(dns.Domain) > maxDNSLength || !fqdnPattern.MatchString(dns.Domain) {
		return app.Errorf(http.StatusBadRequest, "Invalid dns domain '%s': must be a lowercase fully-qualified name of at least two "+
			"dot-separated dns labels (letters, digits and inner hyphens, no leading or trailing hyphen), at most %d characters. "+
			"It becomes what an authoritative nameserver answers, so a second spelling of one hostname is not accepted.",
			dns.Domain, maxDNSLength)
	}
	if !slices.Contains(strings.Fields(dnsTypes), dns.Type) {
		return app.Errorf(http.StatusBadRequest, "dns type is required (one of A, AAAA, CNAME)")
	}
	if !validRecordValue(dns.Value) {
		return app.Errorf(http.StatusBadRequest, "Invalid dns value for %s record '%s': a value is required for every type — a CNAME "+
			"with no target is not a record — and must carry no whitespace or control characters.", dns.Type, dns.Domain)
	}
	return nil
}

func validRecordValue(v string) bool {
	if strings.TrimSpace(v) == "" || len(v) > maxDNSLength {
		return false
	}
	for _, r := range v {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// reservedSlugs are the routing segments no project may take (Java
// ProjectService.RESERVED_SLUGS).
var reservedSlugs = []string{
	"services", "daemons", "libs", "frontends", "cli", "images", "components", "api", "q", "main-navigation",
	"projects", "ci", "workspaces", "artifacts", "docs", "configuration", "observability", "githost", "git", "v2",
	"events", "deployments", "maintenance", "mirror", "orchestrator", "system", "idp", "stt",
}

// Refusal says why slug is reserved, "" when it is not (Java
// ReservedSlugs.refusal).
func (s Service) Refusal(slug string) string {
	candidate := strings.TrimSpace(slug)
	if candidate == "" {
		return ""
	}
	if slices.Contains(reservedSlugs, candidate) {
		return "The slug '" + candidate + "' is reserved. A slug is the first path segment of every address on every" +
			" application host, and that segment already routes something else — a repository" +
			" category, a platform path, or an application's own segment. Choose another."
	}
	if slices.Contains(s.D.Config.ReservedEnvironments, strings.ToLower(candidate)) {
		return "The slug '" + candidate + "' is reserved: it names a platform environment. The web editor is served at" +
			" editor.<project>.<domain> while every application is served at" +
			" <app>.<environment>.<domain>, and the edge tells the two apart by reading the" +
			" first two labels of the host — so 'editor." + candidate + ".<domain>' would be read as the application 'editor' in the environment '" +
			candidate + "' and this project's label would vanish. Choose another, or omit the field to have" +
			" one derived from the name."
	}
	return ""
}

// resolveSlug validates a given slug or derives one from the name (Java
// ProjectService.resolveSlug): a given one that is taken is a 409, a derived
// one takes the next free -2, -3, ….
func (s Service) resolveSlug(ctx context.Context, q *store.Queries, name, slug, projectID string) (string, error) {
	if strings.TrimSpace(slug) == "" {
		return s.nextFree(ctx, q, Slugify(name, projectID))
	}
	trimmed := strings.TrimSpace(slug)
	if why := s.Refusal(trimmed); why != "" {
		return "", app.Errorf(http.StatusBadRequest, "%s", why)
	}
	if !slugPattern.MatchString(trimmed) {
		return "", app.Errorf(http.StatusBadRequest, "Invalid project slug '%s': must be 1-40 characters of lowercase letters, digits and "+
			"inner dashes (no leading or trailing dash). It becomes a git path segment and a forge repository name, so it must "+
			"survive both unchanged.", trimmed)
	}
	taken, err := q.ProjectSlugTaken(ctx, trimmed)
	if err != nil {
		return "", err
	}
	if taken {
		return "", app.Errorf(http.StatusConflict, "The slug '%s' already names another project. A slug is unique: it names this "+
			"project's upstream backup organisation and its wrapper repository ('%s-%s'), so two projects cannot share one. "+
			"Choose another, or omit the field to have one derived from the name.", trimmed, trimmed, trimmed)
	}
	return trimmed, nil
}

func (s Service) nextFree(ctx context.Context, q *store.Queries, base string) (string, error) {
	free := func(c string) (bool, error) {
		if s.Refusal(c) != "" {
			return false, nil
		}
		taken, err := q.ProjectSlugTaken(ctx, c)
		return !taken, err
	}
	if ok, err := free(base); ok || err != nil {
		return base, err
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		head := base
		if len(base)+len(suffix) > maxSlugLength {
			head = strings.TrimRight(base[:maxSlugLength-len(suffix)], "-")
		}
		ok, err := free(head + suffix)
		if err != nil {
			return "", err
		}
		if ok {
			return head + suffix, nil
		}
	}
}

// Slugify derives a project slug from a name (Java ProjectService.slugify).
func Slugify(name, projectID string) string {
	slug := strings.Trim(nonSlugChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(slug) > maxSlugLength {
		slug = strings.TrimRight(slug[:maxSlugLength], "-")
	}
	if slug == "" {
		return "project-" + strings.ToLower(projectID[:min(8, len(projectID))])
	}
	return slug
}

// Update renames or re-describes a project: a blank name keeps the name,
// an absent description keeps the description.
func (s Service) Update(ctx context.Context, id string, name, description *string) (store.Project, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return p, err
	}
	newName, newDesc := p.Name, p.Description
	if name != nil && strings.TrimSpace(*name) != "" {
		newName = *name
	}
	if description != nil {
		newDesc = description
	}
	return store.New(s.D.DB).UpdateProject(ctx, store.UpdateProjectParams{ID: id, Name: newName, Description: newDesc})
}

// Delete removes the project and its repositories, then announces
// ProjectDeleted. Its work stays, as in Java, whose work rows live in
// another database.
func (s Service) Delete(ctx context.Context, id string) error {
	p, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	// The named agents and the desk go first (Java FrontDeskHooks.projectDeleting).
	s.D.Desks().ProjectDeleting(ctx, id)
	if err := s.D.Repositories.DeleteProjectRepositories(ctx, id, p.Slug); err != nil {
		return err
	}
	if _, err := store.New(s.D.DB).DeleteProject(ctx, id); err != nil {
		return err
	}
	now := s.D.Clock()
	s.D.Publisher().Publish(ctx, events.NameProjectDeleted, now, events.ProjectDeleted{
		ProjectID: id, Slug: p.Slug, DeletedAt: events.Instant(now),
	})
	return nil
}

func storeList(r *http.Request, s Service) ([]store.Project, error) {
	return store.New(s.D.DB).ListProjects(r.Context())
}

// Slugs are the slugs of the projects ids name, in one query. An id naming
// no project is left out.
func (s Service) Slugs(ctx context.Context, ids []string) (map[string]string, error) {
	rows, err := store.New(s.D.DB).ProjectSlugs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Slug
	}
	return out, nil
}
