package agentconfig

import (
	"context"

	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The shapes of the API, as docs/openapi.yml has them.
type (
	ImageVersion = apigen.AgentCapabilityImageVersionDto
	Capability   = apigen.AgentHarnessCapabilityDto
)

// shippedCapability is a harness nobody reported (Java
// AgentCapabilityDefaults.shipped): not authenticated, because nobody looked.
func shippedCapability(harness string) Capability {
	c := Capability{Harness: harness, DisplayName: agentdefaults.HarnessDisplayName(harness), Models: []string{}, EffortSupported: false, EffortLevels: []string{},
		AuthDetail: "No container has reported; nobody has checked whether this harness is signed in.",
		Shipped:    true, OtherImageVersions: []ImageVersion{},
		ImageVersion: "", HarnessVersion: "", ModelsEnumerated: false, Authenticated: false, ProbeFailed: false, ProbeDetail: "", ReportedBy: "", ReportedAt: nil}
	switch harness {
	case apigen.AgentHarnessClaude.String():
		c.EffortSupported = true
		c.Models = []string{"opus", "sonnet", "haiku", "fable"}
		c.EffortLevels = []string{"low", "medium", "high", "xhigh", "max"}
	case apigen.AgentHarnessAgy.String(): // qits-5160: Antigravity, shaped like Claude
		c.EffortSupported = true
		c.Models = []string{"gemini-4-neon", "gemini-4-carbon", "gemini-helium", "gemini-4-hydrogen",
			"gemini-pro-orchestrator", "claude-opus-5-5", "claude-sonnet-5-5"}
		c.EffortLevels = []string{"none", "low", "medium", "high", "xhigh", "max"}
	}
	return c
}

// Capabilities are one entry per harness, in the harnesses' order: the
// newest report whole, with the older builds listed, or the shipped one.
func (s Service) Capabilities(ctx context.Context) ([]Capability, error) {
	rows, err := s.q().ListCapabilitiesNewestFirst(ctx)
	if err != nil {
		return nil, err
	}
	byHarness := map[string][]store.AgentHarnessCapability{}
	for _, r := range rows {
		byHarness[r.Harness] = append(byHarness[r.Harness], r)
	}
	out := []Capability{}
	for _, h := range agentdefaults.Harnesses() {
		reports := byHarness[h]
		if len(reports) == 0 {
			out = append(out, shippedCapability(h))
			continue
		}
		newest := reports[0]
		others := make([]ImageVersion, 0, len(reports)-1)
		for _, r := range reports[1:] {
			others = append(others, ImageVersion{ImageVersion: r.ImageVersion, ReportedAt: instant(r)})
		}
		out = append(out, Capability{Harness: newest.Harness, DisplayName: agentdefaults.HarnessDisplayName(newest.Harness), ImageVersion: newest.ImageVersion,
			HarnessVersion: newest.HarnessVersion, Models: decodeLines(newest.Models), ModelsEnumerated: newest.ModelsEnumerated,
			EffortSupported: newest.EffortSupported, EffortLevels: decodeLines(newest.EffortLevels),
			Authenticated: newest.Authenticated, AuthDetail: newest.AuthDetail, ProbeFailed: newest.ProbeFailed,
			ProbeDetail: newest.ProbeDetail, ReportedBy: newest.ReportedBy, ReportedAt: instant(newest),
			OtherImageVersions: others,
			Shipped:            false})
	}
	return out, nil
}

// NotSignedIn is why a harness cannot be used that nobody is signed in to.
const NotSignedIn = "it is not signed in"

// SignedOut are the harnesses that are not signed in, by name, with
// NotSignedIn. One that no container has reported yet is not known to be
// signed out: the first agent has to start.
func (s Service) SignedOut(ctx context.Context) (map[string]string, error) {
	list, err := s.Capabilities(ctx)
	out := map[string]string{}
	for _, c := range list {
		if !c.Shipped && !c.Authenticated {
			out[c.Harness] = NotSignedIn
		}
	}
	return out, err
}

func instant(r store.AgentHarnessCapability) *string {
	v := events.Instant(r.ReportedAt)
	return &v
}

// Record writes a report, one row per (harness, image version): a
// container restarting on the same build replaces its own row. It answers
// the number of rows written. A harness this build does not know yet — one a
// newer image probes — is skipped with a warning rather than refusing the
// report, so the harnesses it does know are still recorded (qits-5160); a
// report entry naming no harness at all is malformed and still refused.
func (s Service) Record(ctx context.Context, r workspaces.CapabilityReport) (int, error) {
	if len(r.Capabilities) == 0 {
		return 0, badRequest("A capability report must name at least one harness")
	}
	image := wording.Trim(r.ImageVersion)
	reporter := "unnamed"
	if wording.Strip(r.ReportedBy) != "" {
		reporter = wording.Trim(r.ReportedBy)
	}
	now := s.D.Clock()
	written := 0
	err := s.inTx(ctx, func(q *store.Queries) error {
		for _, h := range r.Capabilities {
			if wording.Blank(h.Harness) {
				return badRequest("A capability report entry must name its harness (known: CLAUDE, KIMI, AGY)")
			}
			harness, ok := parseEnum(h.Harness, agentdefaults.Harnesses())
			if !ok {
				s.log().Warn("skipping an unknown harness in a capability report", "harness", *h.Harness,
					"reportedBy", reporter, "imageVersion", image)
				continue
			}
			levels := []string{}
			if enum.Or(h.EffortSupported) {
				levels = nullsSpelled(h.EffortLevels)
			}
			if err := q.UpsertCapability(ctx, store.UpsertCapabilityParams{ID: ids.New().String(), Harness: harness,
				ImageVersion: image, HarnessVersion: h.HarnessVersion, Models: encodeLines(nullsSpelled(h.Models)),
				EffortLevels: encodeLines(levels), ModelsEnumerated: enum.Or(h.ModelsEnumerated), EffortSupported: enum.Or(h.EffortSupported),
				Authenticated: enum.Or(h.Authenticated), AuthDetail: h.AuthDetail, ProbeFailed: enum.Or(h.ProbeFailed),
				ProbeDetail: h.ProbeDetail, ReportedBy: reporter, ReportedAt: now}); err != nil {
				return err
			}
			written++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return written, nil
}

// nullsSpelled is a list as Java's String.join writes it: a null as "null".
func nullsSpelled(values []*string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = orNull(v)
	}
	return out
}
