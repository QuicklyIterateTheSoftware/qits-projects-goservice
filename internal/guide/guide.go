// Package guide serves the development guide (Java DevelopmentGuideController):
// one Markdown text per kind of caller, detected from the bearer or named
// with ?for=. Its parts are agent configuration surfaces (guide.<variant>
// and guide.flow) and each holder's brief is its surface's live prompt, so
// an edit there shows here (Java DevelopmentGuideService).
package guide

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Variant is one kind of caller the guide is written for.
type Variant struct {
	Name, Description string
	// holder is the surface whose prompt is the holder's brief, shown under
	// "## Your brief" (Java DevelopmentGuideDefaults.HOLDER_SURFACE).
	holder string
}

// Variants in the Java order.
var Variants = []Variant{
	{Name: "workstation", Description: "A person on a workstation: sign-in, Git, registries, builds and releases."},
	{Name: "agent", Description: "A workspace agent: its brief and the development flow.", holder: agentdefaults.TicketDispatch},
	{Name: "desk", Description: "The delivery desk: its brief and the development flow.", holder: agentdefaults.ProjectDelivery},
	{Name: "refinement", Description: "A refinement room: its brief and the development flow.", holder: agentdefaults.ProjectWork},
	{Name: "project-agent", Description: "A worker or a long-running project agent: getting, holding and waiting on work, then the development flow."},
	// No token says that its agent is ad-hoc, so Detect never picks this one: the CLI of an ad-hoc
	// workspace asks for it (qits-4753).
	{Name: "adhoc", Description: "An ad-hoc agent that a person leads from a terminal: it takes work only when asked, then the development flow."},
}

func find(name string) (Variant, bool) {
	for _, v := range Variants {
		if v.Name == name {
			return v, true
		}
	}
	return Variant{}, false
}

// Detect is the variant the caller is: the desk, a refinement room (an
// entity claim), a project agent, a workspace agent, else a workstation.
func Detect(c caller.Caller) string {
	switch {
	case c.Has(caller.Desk):
		return "desk"
	case c.Claim(caller.ClaimEntity) != "":
		return "refinement"
	case c.IsProjectAgent():
		return "project-agent"
	case c.HasAny(caller.Agent, caller.AdminAgent):
		return "agent"
	}
	return "workstation"
}

// detect is Detect, but for a worker (qits-5421): its token is that of the agent of
// one item, so qits-workspaces is asked. It reads what a project agent reads.
func (s Service) detect(ctx context.Context, c caller.Caller) (string, error) {
	name := Detect(c)
	id := c.HolderID()
	if name != "agent" || id == "" || s.D.Assignees == nil || s.D.Assignees.Agents == nil {
		return name, nil
	}
	a, err := s.D.Assignees.Agents.AgentByID(ctx, id)
	if err != nil {
		s.D.Log.Warn("the guide's variant is not known: qits-workspaces did not say what the agent is", "agent", id, "error", err)
		// Without the queue there are no workers, unless a person made one.
		if on, err := (agentconfig.Service{D: s.D}).QueueOn(ctx); !on || err != nil {
			return name, err
		}
		return "", app.Errorf(http.StatusServiceUnavailable, "qits-workspaces did not say what kind of agent you are. Try again, or name the guide: "+
			"`qits help guide --for project-agent` as a worker, `--for agent` as the agent of one item.")
	}
	if a != nil && a.Kind == workspaces.KindWorker {
		return "project-agent", nil
	}
	return name, nil
}

// Render is a variant's Markdown: its part, the holder's brief where it has
// a holder, then the flow for every variant but the workstation, each
// stripped and left out when blank; domain replaces "<domain>" when set.
// adminAgent adds to the ad-hoc guide what an admin agent has to know.
func Render(ctx context.Context, s agentconfig.Service, v Variant, domain string, adminAgent bool) (string, error) {
	var parts []string
	add := func(prefix, text string) {
		if t := wording.Strip(text); t != "" {
			parts = append(parts, prefix+t)
		}
	}
	part, err := s.Surface(ctx, agentdefaults.GuideKey(v.Name))
	if err != nil {
		return "", err
	}
	add("", part.SystemPrompt)
	if adminAgent && v.Name == "adhoc" {
		add("", agentdefaults.AdhocAdmin)
	}
	if v.holder != "" {
		holder, err := s.Surface(ctx, v.holder)
		if err != nil {
			return "", err
		}
		brief := holder.SystemPrompt
		if wording.Strip(brief) == "" {
			brief = holder.InitialPrompt
		}
		add("## Your brief\n\n", brief)
	}
	if v.Name != "workstation" {
		flow, err := s.Surface(ctx, agentdefaults.FlowKey)
		if err != nil {
			return "", err
		}
		text := flow.SystemPrompt
		if v.Name == "desk" {
			text = without(text, notForTheDesk)
		}
		add("", text)
	}
	md := strings.Join(parts, "\n\n") + "\n"
	if d := wording.Strip(domain); d != "" {
		md = strings.ReplaceAll(md, "<domain>", d)
	}
	return md, nil
}

// notForTheDesk are the sections of the flow for who writes code: the desk writes none.
var notForTheDesk = []string{"Go repositories", "Go services on Postgres", "See what a program you start does",
	"Calls to the outside go through the egress proxy"}

// without leaves the sections with these titles out of a text.
func without(text string, titles []string) string {
	parts := strings.Split(text, "\n## ")
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool {
		title, _, _ := strings.Cut(p, "\n")
		return slices.Contains(titles, title)
	}), "\n## ")
}

// Hash is the first 16 hex digits of the Markdown's SHA-256.
func Hash(md string) string {
	sum := sha256.Sum256([]byte(md))
	return hex.EncodeToString(sum[:])[:16]
}

// RenderHash is the hash of variant's guide as it renders now (Java
// DevelopmentGuideService.renderHash); "" when it cannot be rendered.
func RenderHash(ctx context.Context, d *app.Deps, variant string) string {
	v, ok := find(variant)
	if !ok {
		return ""
	}
	md, err := Render(ctx, agentconfig.Service{D: d}, v, d.Config.Domain, false)
	if err != nil {
		return ""
	}
	return Hash(md)
}

// Pointer tells an agent to read the guide with this hash, "" when not known.
// The delivery desk gets Mark instead.
func Pointer(hash string) string {
	if hash == "" {
		return "Run qits help guide first."
	}
	return "Run qits help guide first (guide-hash " + hash + "; read it again only when the hash is new)."
}

// Mark names the guide's hash in a message to the delivery desk, whose brief says
// what it is for; "" when the hash is not known.
func Mark(hash string) string {
	if hash == "" {
		return ""
	}
	return "guide " + hash
}

func (s Service) getDevelopmentGuide(ctx context.Context, call apigen.GetDevelopmentGuideCall) (none apigen.GetDevelopmentGuideAnswer, _ error) {
	wanted := call.For()
	detected := strings.TrimSpace(wanted) == ""
	name := strings.ToLower(strings.TrimSpace(wanted))
	if detected {
		var err error
		if name, err = s.detect(ctx, caller.From(ctx)); err != nil {
			return none, err
		}
	}
	v, ok := find(name)
	if !ok {
		known := make([]string, len(Variants))
		for i, v := range Variants {
			known[i] = v.Name
		}
		return none, app.Errorf(http.StatusBadRequest, "Unknown guide variant: %s (known: %s)", wanted, strings.Join(known, ", "))
	}
	md, err := Render(ctx, agentconfig.Service{D: s.D}, v, s.D.Config.Domain,
		caller.From(ctx).Has(caller.AdminAgent))
	if err != nil {
		return none, err
	}
	return apigen.GetDevelopmentGuide200(apigen.GuideResponse{Variant: v.Name, Detected: detected, Markdown: md, Hash: Hash(md)}), nil
}

func (s Service) listDevelopmentGuideVariants(ctx context.Context, call apigen.ListDevelopmentGuideVariantsCall) (none apigen.ListDevelopmentGuideVariantsAnswer, _ error) {
	out := make([]apigen.GuideVariantDto, len(Variants))
	for i, v := range Variants {
		out[i] = apigen.GuideVariantDto{Name: v.Name, Description: v.Description}
	}
	return apigen.ListDevelopmentGuideVariants200(apigen.GuideVariantsResponse{Variants: out}), nil
}
