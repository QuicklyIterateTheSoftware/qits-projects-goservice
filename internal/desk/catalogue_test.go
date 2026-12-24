package desk_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// probed is a live runner whose agents run in workspace 7, which answers report.
type probed struct {
	*live
	report agentconfig.CapabilityReport
	fails  error
	placed bool
	asked  []int64
}

func (p *probed) ProjectAgents(ctx context.Context, project string) ([]workspaces.RunningAgent, error) {
	out, err := p.live.ProjectAgents(ctx, project)
	if p.placed {
		row := int64(7)
		for i := range out {
			out[i].WorkspaceRowID = &row
		}
	}
	return out, err
}

func (p *probed) WorkspaceHarnesses(_ context.Context, workspace int64) (agentconfig.CapabilityReport, error) {
	p.asked = append(p.asked, workspace)
	return p.report, p.fails
}

// The keeper records what the harnesses in a project's workspace can do: once
// it has a report hourly, else every five minutes, never on every pass
// (qits-4854).
func TestTheKeeperReadsTheHarnessCatalogue(t *testing.T) {
	p := &probed{live: &live{}}
	f := setup(t, elsewhere(p))
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	f.env.Deps.Now = func() time.Time { return now }
	f.alwaysOn(false)
	catalogue := func() agentconfig.Capability {
		t.Helper()
		all, err := agentconfig.Service{D: f.env.Deps}.Capabilities(bg)
		if err != nil {
			t.Fatal(err)
		}
		return all[0]
	}
	pass := func(after time.Duration, asked int, why string) {
		t.Helper()
		now = now.Add(after)
		f.svc.Pass(bg)
		if len(p.asked) != asked {
			t.Fatalf("%s: asked %v", why, p.asked)
		}
	}

	pass(0, 0, "its agent has no workspace yet")
	p.placed, p.fails = true, errors.New("503")
	pass(time.Minute, 0, "not on every pass")
	pass(5*time.Minute, 1, "placed")
	p.fails = nil
	pass(5*time.Minute, 2, "the daemon was not ready")
	if c := catalogue(); !c.Shipped {
		t.Fatalf("an empty report changed the catalogue: %+v", c)
	}
	claude, yes, model := "CLAUDE", true, "opus"
	p.report = agentconfig.CapabilityReport{ReportedBy: "qits-workspace-daemon", ImageVersion: "2026.1224.1",
		Capabilities: []apigen.HarnessCapabilityReport{{Harness: &claude, HarnessVersion: "2.1.0", Models: []*string{&model}, Authenticated: &yes}}}
	pass(5*time.Minute, 3, "nothing was probed yet")
	c := catalogue()
	if c.Shipped || c.ImageVersion != "2026.1224.1" || c.HarnessVersion != "2.1.0" || c.ReportedBy != "qits-workspace-daemon" || !c.Authenticated ||
		c.ReportedAt == nil || *c.ReportedAt != "2026-12-24T10:16:00Z" {
		t.Fatalf("the catalogue reads %+v", c)
	}
	pass(59*time.Minute, 3, "within the hour")
	pass(time.Minute, 4, "after an hour")
	if p.asked[3] != 7 {
		t.Fatal(p.asked)
	}

	// A harness the platform does not know changes nothing.
	unknown := "OTHER"
	p.report.Capabilities[0].Harness = &unknown
	pass(time.Hour, 5, "after another")
	if c := catalogue(); *c.ReportedAt != "2026-12-24T11:16:00Z" {
		t.Fatalf("the catalogue reads %+v", c)
	}
}
