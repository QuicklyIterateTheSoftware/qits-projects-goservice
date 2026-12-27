// Package caller reads who is calling from the checked bearer: the roles,
// the name and the claims the Java service reads (Java AgentAccess,
// EntitiesPrincipal).
package caller

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"qits.wohlben.eu/qits-integrations-golib/auth"
)

// The roles the Java service names.
const (
	Admin      = "qits:admin"
	AdminAgent = "qits:admin-agent"
	DeskAdmin  = "qits:desk-admin"
	Desk       = "qits:desk"
	Agent      = "qits:agent"
	System     = "qits:system"
	CIRun      = "qits:ci-run"
)

// The claims the Java service reads beside the roles.
const (
	ClaimProject     = "project"
	ClaimContextKind = "context_kind"
	ClaimEntity      = "entity"
	// ClaimAgent is the id of a work agent or an ad-hoc agent, ClaimAgentID
	// that of any agent.
	ClaimAgent   = "agent"
	ClaimAgentID = "agent_id"
	// ProjectAgentContextKind is a long-running project agent's context_kind.
	ProjectAgentContextKind = "project-agent"
	// DeskContextKind is the platform's delivery desk's context_kind.
	DeskContextKind = "desk-delivery"
	// The context_kind of a work agent's and an ad-hoc agent's token, and of
	// one with qits:admin-agent.
	workspaceContextKind      = "workspace"
	workspaceAdminContextKind = "workspace-admin"
	namedAgentContextKind     = "named-agent"
	refinementContextKind     = "refinement"
)

// agentKinds are the context_kinds of the agents whose token may lack the
// project claim (qits-5427). No other token without it is an agent's.
var agentKinds = []string{workspaceContextKind, workspaceAdminContextKind, ProjectAgentContextKind, namedAgentContextKind,
	refinementContextKind, "desk-session"}

// Caller is the checked caller of one request.
type Caller struct {
	claims *auth.Claims
	raw    jwt.MapClaims
	// platform is the id of the platform's own project; "" when it was not
	// read, which makes no token with a project claim the platform's desk or
	// its named agent.
	platform string
}

// PlatformProject is the slug of the platform's own project. The platform has
// one delivery desk, that project's (owner ruling 2026-12-23, qits-5058), and
// one UI builder, which runs beside it (qits-5404).
const PlatformProject = "qits"

type platformKey struct{}

// WithPlatformProject is ctx with the id of the platform's own project, for
// From.
func WithPlatformProject(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, platformKey{}, id)
}

// From is the caller of ctx; a zero Caller (no roles, no name) when the
// request carried no checked bearer.
func From(ctx context.Context) Caller {
	c := auth.ClaimsFrom(ctx)
	if c == nil {
		return Caller{}
	}
	raw := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(c.Raw, raw); err != nil {
		raw = jwt.MapClaims{}
	}
	platform, _ := ctx.Value(platformKey{}).(string)
	return Caller{claims: c, raw: raw, platform: platform}
}

// Anonymous is true without a checked bearer.
func (c Caller) Anonymous() bool { return c.claims == nil }

// Has is true when the caller holds role.
func (c Caller) Has(role string) bool {
	return c.claims != nil && slices.Contains(c.claims.Groups, role)
}

// HasAny is true when the caller holds one of roles.
func (c Caller) HasAny(roles ...string) bool {
	for _, r := range roles {
		if c.Has(r) {
			return true
		}
	}
	return false
}

// BoundEntity is the entity claim, trimmed, and whether it binds the caller
// to an entity at all (Java EntitiesPrincipal.entityOf). A blank claim names
// no entity and binds to nothing, as an absent one does (qits-3441). A value
// that is no string is read as its text, and a malformed one still binds.
func (c Caller) BoundEntity() (string, bool) {
	v, ok := c.raw[ClaimEntity]
	if !ok || v == nil {
		return "", false
	}
	text, isText := v.(string)
	if !isText {
		text = fmt.Sprint(v)
	}
	trimmed := strings.TrimFunc(text, func(r rune) bool { return r <= ' ' })
	return trimmed, trimmed != ""
}

// Claim is a string claim, "" when absent or blank.
func (c Caller) Claim(name string) string {
	if v, ok := c.raw[name].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// Subject is the token's subject.
func (c Caller) Subject() string {
	if c.claims == nil {
		return ""
	}
	return c.claims.Subject
}

// Name is the caller's name as Quarkus gives it: upn, then
// preferred_username, then sub.
func (c Caller) Name() string {
	if c.claims == nil {
		return ""
	}
	if v := c.Claim("upn"); v != "" {
		return v
	}
	if v := c.Claim("preferred_username"); v != "" {
		return v
	}
	return c.claims.Subject
}

// Author is the one name a caller writes under: its agent claim when that is
// a UUID, else its principal's name (Java EntitiesPrincipal.commentAuthor); ""
// for none. A comment's author and an image's uploader are this name.
func (c Caller) Author() string {
	if a := c.Claim(ClaimAgent); agentID.MatchString(a) {
		return a
	}
	return c.Name()
}

// NamesNoProject is true for the token of one of agentKinds that has no
// project claim. One whose claims agent and agent_id name two agents is
// nobody's, so it is false for it.
func (c Caller) NamesNoProject() bool {
	if !c.noProject() || !slices.Contains(agentKinds, c.Claim(ClaimContextKind)) {
		return false
	}
	a, id := c.Claim(ClaimAgent), c.Claim(ClaimAgentID)
	return a == "" || id == "" || strings.EqualFold(a, id)
}

// IsFreeAgent is true for an agent that is bound to no project (qits-5427):
// NamesNoProject, with qits:agent and none of the wider roles, and not the
// desk. It may read, comment and create in every project; what it may change
// follows the items it holds (access.Items).
func (c Caller) IsFreeAgent() bool {
	return c.NamesNoProject() && c.IsBoundAgent(Admin, AdminAgent, System) && !c.IsDesk()
}

// HolderID is the id by which an agent without the project claim holds items:
// the claim agent, else, for a project agent only, agent_id. "" for an agent
// that holds none by an id: a named agent, a refinement room, a desk session.
func (c Caller) HolderID() string {
	if !c.NamesNoProject() {
		return ""
	}
	var id string
	switch c.Claim(ClaimContextKind) {
	case workspaceContextKind, workspaceAdminContextKind:
		id = c.Claim(ClaimAgent)
	case ProjectAgentContextKind:
		if id = c.Claim(ClaimAgent); !agentID.MatchString(id) {
			id = c.Claim(ClaimAgentID)
		}
	}
	if !agentID.MatchString(id) {
		return ""
	}
	return id
}

// RefinedEntity is the item a refinement room's token names, by its id or its
// qualified id; "" for any other token.
func (c Caller) RefinedEntity() string {
	if c.Claim(ClaimContextKind) != refinementContextKind {
		return ""
	}
	bound, _ := c.BoundEntity()
	return bound
}

// IsNamedAgent is a named agent's token, as the UI builder's.
func (c Caller) IsNamedAgent() bool { return c.Claim(ClaimContextKind) == namedAgentContextKind }

var agentID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsDesk is true for the delivery desk's token: qits:desk without a wider
// role (Java AgentAccess.isDesk).
func (c Caller) IsDesk() bool {
	return c.Has(Desk) && !c.HasAny(Admin, AdminAgent, System)
}

// IsDeskAdmin is true for the delivery desk's coordinator rights:
// qits:desk-admin without a wider role (Java AgentAccess.isDeskAdmin,
// qits-3436).
func (c Caller) IsDeskAdmin() bool {
	return c.Has(DeskAdmin) && !c.HasAny(Admin, AdminAgent, System)
}

// IsPlatformWide is true for a token that reaches every project: qits:admin,
// qits:admin-agent or qits:system (Java AgentAccess.isPlatformWide,
// qits-3436).
func (c Caller) IsPlatformWide() bool {
	return c.HasAny(Admin, AdminAgent, System)
}

// IsBoundAgent is true for an agent's token without any of wider (Java
// AgentAccess.isBoundAgent).
func (c Caller) IsBoundAgent(wider ...string) bool {
	return c.Has(Agent) && !c.HasAny(wider...)
}

// CoversProject is true when the token's project claim names projectID, or
// is "*" (Java MachineIdentity.claimMatches), and for the platform's desk,
// with the claim or without it, in every project.
func (c Caller) CoversProject(projectID string) bool {
	p := c.Claim(ClaimProject)
	return p != "" && (p == projectID || p == "*") || projectID != "" && c.IsPlatformDesk()
}

// IsPlatformDesk is true for the platform's one delivery desk, which serves
// every project (qits-5058): a desk's token whose project claim is the
// platform's own project, or one of the kind DeskContextKind with no project
// claim (qits-5426), which needs no read of that project. No other desk, no
// agent and no qits:desk-admin without qits:desk is it.
func (c Caller) IsPlatformDesk() bool {
	if !c.IsDesk() {
		return false
	}
	if c.noProject() {
		return c.Claim(ClaimContextKind) == DeskContextKind
	}
	return c.platform != "" && c.Claim(ClaimProject) == c.platform
}

// IsPlatformNamedAgent is true for a named agent beside the platform's desk, the
// UI builder, which draws for every project (qits-5404): qits:agent without a
// wider role or a desk's, of the kind named-agent, whose project claim is the
// platform's own project. It reads, comments and adds in every project; it
// changes other projects' items no more than any agent of its project
// (access.RequireProject). While that project is not read, no token is it.
func (c Caller) IsPlatformNamedAgent() bool {
	return c.IsBoundAgent(Admin, AdminAgent, System, Desk, DeskAdmin) && c.IsNamedAgent() &&
		c.platform != "" && c.Claim(ClaimProject) == c.platform
}

// noProject is true when the token has no project claim: absent, null or
// blank. A claim that is no string is there.
func (c Caller) noProject() bool {
	v, ok := c.raw[ClaimProject]
	if !ok || v == nil {
		return true
	}
	text, isText := v.(string)
	return isText && strings.TrimSpace(text) == ""
}

// HomeProject is the id of the project the caller acts from: its project
// claim, and for the platform's desk without one the platform's own project.
// "" when there is none, or when that project was not read.
func (c Caller) HomeProject() string {
	if c.noProject() && c.IsPlatformDesk() {
		return c.platform
	}
	return c.Claim(ClaimProject)
}

// IsPerson is true for a person's own CLI token (Java PersonCheck): the
// credential type "cli", no context kind, no client group, and qits:admin or
// qits:admin-agent. A browser session reaches this service the same way: the
// SPA's calls carry the person's bearer.
func (c Caller) IsPerson() bool {
	if c.claims == nil || c.claims.CredentialType != "cli" || c.Claim(ClaimContextKind) != "" {
		return false
	}
	for _, g := range c.claims.Groups {
		if strings.HasPrefix(g, "clients/") {
			return false
		}
	}
	return c.HasAny(Admin, AdminAgent)
}

// IsDeskMover is a desk moving work: qits:desk without qits:admin or
// qits:admin-agent (Java EntityMovers).
func (c Caller) IsDeskMover() bool {
	return c.Has(Desk) && !c.HasAny(Admin, AdminAgent)
}

// IsProjectAgent is a long-running project agent's token.
func (c Caller) IsProjectAgent() bool {
	return c.Claim(ClaimContextKind) == ProjectAgentContextKind
}

// Self is this service acting on its own behalf in process, with qits:system
// under name (Java DeskTriggerIssues.SELF): what the work APIs check of a
// platform service, with no token behind it.
func Self(name string) Caller {
	c := &auth.Claims{Groups: []string{System}}
	c.Subject = name
	return Caller{claims: c, raw: jwt.MapClaims{"sub": name}}
}

// Absent is who once asked for what this service completes now, for the name
// and the turns of a comment: author is what Author answered then, name what
// people call them. It has no role.
func Absent(author, name string) Caller {
	c := &auth.Claims{}
	c.Subject = author
	raw := jwt.MapClaims{"sub": author, "name": name}
	if agentID.MatchString(author) {
		raw[ClaimAgent] = author
	}
	return Caller{claims: c, raw: raw}
}
