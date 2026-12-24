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
)

// The shapes of the API, as docs/openapi.yml has them.
type (
	ImageVersion = apigen.AgentCapabilityImageVersionDto
	Capability   = apigen.AgentHarnessCapabilityDto
)

// shippedCapability is a harness nobody reported (Java
// AgentCapabilityDefaults.shipped): not authenticated, because nobody looked.
func shippedCapability(harness string) Capability {
	claude := harness == agentdefaults.HarnessClaude
	c := Capability{Harness: harness, Models: []string{}, EffortSupported: claude, EffortLevels: []string{},
		AuthDetail: "No container has reported; nobody has checked whether this harness is signed in.",
		Shipped:    true, OtherImageVersions: []ImageVersion{},
		ImageVersion: "", HarnessVersion: "", ModelsEnumerated: false, Authenticated: false, ProbeFailed: false, ProbeDetail: "", ReportedBy: "", ReportedAt: nil}
	if claude {
		c.Models = []string{"opus", "sonnet", "haiku", "fable"}
		c.EffortLevels = []string{"low", "medium", "high", "xhigh", "max"}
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
		out = append(out, Capability{Harness: newest.Harness, ImageVersion: newest.ImageVersion,
			HarnessVersion: newest.HarnessVersion, Models: decodeLines(newest.Models), ModelsEnumerated: newest.ModelsEnumerated,
			EffortSupported: newest.EffortSupported, EffortLevels: decodeLines(newest.EffortLevels),
			Authenticated: newest.Authenticated, AuthDetail: newest.AuthDetail, ProbeFailed: newest.ProbeFailed,
			ProbeDetail: newest.ProbeDetail, ReportedBy: newest.ReportedBy, ReportedAt: instant(newest),
			OtherImageVersions: others,
			Shipped:            false})
	}
	return out, nil
}

func instant(r store.AgentHarnessCapability) *string {
	v := events.Instant(r.ReportedAt)
	return &v
}

// HarnessReport is one harness as a container's daemon probed it.
type HarnessReport = apigen.HarnessCapabilityReport

// CapabilityReport is one container's whole report (Java
// CapabilityReportRequest); other members, such as agents, are ignored.
type CapabilityReport = apigen.CapabilityReportRequest

// Record writes a report, one row per (harness, image version): a
// container restarting on the same build replaces its own row. It answers
// the number of rows written; an unknown harness writes none.
func (s Service) Record(ctx context.Context, r CapabilityReport) (int, error) {
	if len(r.Capabilities) == 0 {
		return 0, badRequest("A capability report must name at least one harness")
	}
	image := wording.Trim(r.ImageVersion)
	reporter := "unnamed"
	if wording.Strip(r.ReportedBy) != "" {
		reporter = wording.Trim(r.ReportedBy)
	}
	now := s.D.Clock()
	err := s.inTx(ctx, func(q *store.Queries) error {
		for _, h := range r.Capabilities {
			harness, ok := parseEnum(h.Harness, agentdefaults.Harnesses())
			if !ok {
				return badRequest("Unknown harness in capability report: " + orNull(h.Harness) + " (known: CLAUDE, KIMI)")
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
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(r.Capabilities), nil
}

// nullsSpelled is a list as Java's String.join writes it: a null as "null".
func nullsSpelled(values []*string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = orNull(v)
	}
	return out
}
