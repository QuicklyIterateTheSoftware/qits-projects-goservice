package lifecycle

import (
	"slices"
	"sort"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

// Properties are every property in declaration order.
var Properties = []apigen.EntityProperty{
	apigen.EntityPropertyTitle, apigen.EntityPropertySlug, apigen.EntityPropertyDescription, apigen.EntityPropertyStatus, apigen.EntityPropertyTicketType, apigen.EntityPropertyImpetus, apigen.EntityPropertyAssignee,
	apigen.EntityPropertyCreatedBy, apigen.EntityPropertySupersededBy, apigen.EntityPropertyRepositoryID, apigen.EntityPropertyImplementedAt, apigen.EntityPropertyImplementingAt,
	apigen.EntityPropertyAcceptanceCriteria, apigen.EntityPropertyRelatedTo,
}

// ServerOwned are the properties no API takes from a caller.
var ServerOwned = []apigen.EntityProperty{apigen.EntityPropertySlug, apigen.EntityPropertyCreatedBy}

// PropWords is a property in words, as refusals name it: "acceptance criteria".
func PropWords(p apigen.EntityProperty) string {
	return strings.ReplaceAll(strings.ToLower(p.String()), "_", " ")
}

// Spec is one archetype's registry entry (Java ArchetypeSpec).
type Spec struct {
	Archetype        string
	Depth            int
	MayBeRoot        bool
	Required         []apigen.EntityProperty
	RequiredAtCreate []apigen.EntityProperty
	Permitted        []apigen.EntityProperty
	LegalStatuses    []string
}

// Permits is true when the archetype has a slot for p.
func (s Spec) Permits(p apigen.EntityProperty) bool { return slices.Contains(s.Permitted, p) }

var specs = map[string]Spec{
	apigen.ArchetypeEpic.String(): {apigen.ArchetypeEpic.String(), 0, true, []apigen.EntityProperty{apigen.EntityPropertyTitle}, []apigen.EntityProperty{apigen.EntityPropertyTitle},
		[]apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertySlug, apigen.EntityPropertyDescription, apigen.EntityPropertyStatus, apigen.EntityPropertySupersededBy, apigen.EntityPropertyAcceptanceCriteria, apigen.EntityPropertyAssignee},
		Lifecycle},
	apigen.ArchetypeTicket.String(): {apigen.ArchetypeTicket.String(), 0, true, []apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertyTicketType, apigen.EntityPropertyStatus},
		[]apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertyTicketType, apigen.EntityPropertyImpetus, apigen.EntityPropertyStatus},
		[]apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertySlug, apigen.EntityPropertyDescription, apigen.EntityPropertyStatus, apigen.EntityPropertyTicketType, apigen.EntityPropertyImpetus, apigen.EntityPropertyAssignee, apigen.EntityPropertyCreatedBy, apigen.EntityPropertyAcceptanceCriteria},
		Lifecycle},
	apigen.ArchetypeFeature.String(): {apigen.ArchetypeFeature.String(), 1, false, []apigen.EntityProperty{apigen.EntityPropertyTitle}, []apigen.EntityProperty{apigen.EntityPropertyTitle},
		[]apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertySlug, apigen.EntityPropertyDescription, apigen.EntityPropertyStatus, apigen.EntityPropertyImplementedAt, apigen.EntityPropertyImplementingAt},
		Lifecycle},
	apigen.ArchetypeTask.String(): {apigen.ArchetypeTask.String(), 2, false, []apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertyRepositoryID}, []apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertyRepositoryID},
		[]apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertySlug, apigen.EntityPropertyDescription, apigen.EntityPropertyStatus, apigen.EntityPropertyRepositoryID, apigen.EntityPropertyImplementedAt, apigen.EntityPropertyImplementingAt},
		Lifecycle},
	apigen.ArchetypeIssue.String(): {apigen.ArchetypeIssue.String(), 0, true, []apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertyDescription}, []apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertyDescription},
		[]apigen.EntityProperty{apigen.EntityPropertyTitle, apigen.EntityPropertySlug, apigen.EntityPropertyDescription, apigen.EntityPropertyStatus, apigen.EntityPropertyCreatedBy, apigen.EntityPropertyRelatedTo},
		IssueStates},
}

// SpecOf is archetype's registry entry.
func SpecOf(archetype string) Spec { return specs[archetype] }

// IsLegalStatus is true when status is one of archetype's.
func IsLegalStatus(archetype, status string) bool {
	return slices.Contains(SpecOf(archetype).LegalStatuses, status)
}

// RequiredOnTransition is what a transition entry must state: the required
// properties and, for an archetype with statuses, the status.
func RequiredOnTransition(archetype string) []apigen.EntityProperty {
	s := SpecOf(archetype)
	out := slices.Clone(s.Required)
	if len(s.LegalStatuses) > 0 && !slices.Contains(out, apigen.EntityPropertyStatus) {
		out = append(out, apigen.EntityPropertyStatus)
	}
	return InVocabularyOrder(out)
}

// InVocabularyOrder is ps in Properties order.
func InVocabularyOrder(ps []apigen.EntityProperty) []apigen.EntityProperty {
	out := []apigen.EntityProperty{}
	for _, p := range Properties {
		if slices.Contains(ps, p) {
			out = append(out, p)
		}
	}
	return out
}

// Violation messages (Java ArchetypeViolation.message).

// MissingRequired: "a TICKET requires ticket type, and none was given".
func MissingRequired(archetype string, p apigen.EntityProperty) string {
	return "a " + archetype + " requires " + PropWords(p) + ", and none was given"
}

// NotPermitted: "a FEATURE has no assignee".
func NotPermitted(archetype string, p apigen.EntityProperty) string {
	return "a " + archetype + " has no " + PropWords(p)
}

// IllegalStatus: "a EPIC has no status X — it is not a word of …".
func IllegalStatus(archetype, status string) string {
	return "a " + archetype + " has no status " + status + " — it is not a word of the entity lifecycle (" +
		strings.Join(States(archetype), ", ") + ")"
}

// Validate is Java Archetypes.validate: the violations of a row whose
// present properties are present, in property order, then the status.
// atCreate picks the create's required set over the update's.
func Validate(archetype string, present map[apigen.EntityProperty]bool, status string, atCreate bool) []string {
	s := SpecOf(archetype)
	required := s.Required
	if atCreate {
		required = s.RequiredAtCreate
	}
	var out []string
	for _, p := range Properties {
		has := present[p]
		if slices.Contains(required, p) && !has {
			out = append(out, MissingRequired(archetype, p))
		} else if has && !s.Permits(p) && !IsDropReference(s, status, p) {
			out = append(out, NotPermitted(archetype, p))
		}
	}
	if status != "" && s.Permits(apigen.EntityPropertyStatus) && !slices.Contains(s.LegalStatuses, status) {
		out = append(out, IllegalStatus(archetype, status))
	}
	return out
}

// IsDropReference: a supersededBy on a DROPPED row of any archetype with a
// lifecycle is permitted.
func IsDropReference(s Spec, status string, p apigen.EntityProperty) bool {
	return p == apigen.EntityPropertySupersededBy && status == Dropped && len(s.LegalStatuses) > 0
}

// Move is one legal move.
type Move struct {
	From, To string
	Kind     apigen.TransitionKind
}

// Moves are every legal move, grouped by From in the machine's order.
var Moves = []Move{
	{Reported, Refined, apigen.TransitionKindForward}, {Reported, Done, apigen.TransitionKindClose}, {Reported, Dropped, apigen.TransitionKindDrop},
	{Refined, ReadyForDev, apigen.TransitionKindForward}, {Refined, Reported, apigen.TransitionKindBack}, {Refined, Done, apigen.TransitionKindClose}, {Refined, Dropped, apigen.TransitionKindDrop},
	{ReadyForDev, Implementing, apigen.TransitionKindForward}, {ReadyForDev, Implemented, apigen.TransitionKindSkip}, {ReadyForDev, Refined, apigen.TransitionKindBack},
	{ReadyForDev, Done, apigen.TransitionKindClose}, {ReadyForDev, Dropped, apigen.TransitionKindDrop},
	{Implementing, Implemented, apigen.TransitionKindForward}, {Implementing, Done, apigen.TransitionKindClose}, {Implementing, Dropped, apigen.TransitionKindDrop},
	{Implemented, Verifying, apigen.TransitionKindForward}, {Implemented, Verified, apigen.TransitionKindSkip}, {Implemented, Implementing, apigen.TransitionKindBack},
	{Implemented, Done, apigen.TransitionKindClose}, {Implemented, Dropped, apigen.TransitionKindDrop},
	{Verifying, Verified, apigen.TransitionKindForward}, {Verifying, Implemented, apigen.TransitionKindBack}, {Verifying, Done, apigen.TransitionKindClose}, {Verifying, Dropped, apigen.TransitionKindDrop},
	{Verified, Done, apigen.TransitionKindForward}, {Verified, Verifying, apigen.TransitionKindBack}, {Verified, Dropped, apigen.TransitionKindDrop},
	{Dropped, Reported, apigen.TransitionKindReopen},
	{Open, Resolved, apigen.TransitionKindSettle}, {Open, Obsolete, apigen.TransitionKindSettle},
}

// Closes is true for the archetypes with CLOSE moves: EPIC, FEATURE, TICKET.
func Closes(archetype string) bool {
	return archetype == apigen.ArchetypeEpic.String() || archetype == apigen.ArchetypeFeature.String() || archetype == apigen.ArchetypeTicket.String()
}

// MovesFrom are archetype's legal moves out of from.
func MovesFrom(archetype, from string) []Move {
	if (archetype == apigen.ArchetypeIssue.String()) != slices.Contains(IssueStates, from) {
		return nil
	}
	var out []Move
	for _, m := range Moves {
		if m.From == from && (m.Kind != apigen.TransitionKindClose || Closes(archetype)) {
			out = append(out, m)
		}
	}
	return out
}

// MoveOf is archetype's move from → to; ok is false when it is not legal.
func MoveOf(archetype, from, to string) (Move, bool) {
	for _, m := range MovesFrom(archetype, from) {
		if m.To == to {
			return m, true
		}
	}
	return Move{}, false
}

// IsClose is true when from → to is a CLOSE of archetype.
func IsClose(archetype, from, to string) bool {
	m, ok := MoveOf(archetype, from, to)
	return ok && m.Kind == apigen.TransitionKindClose
}

// Gated is true for the kinds of move gates judge: FORWARD, SKIP, CLOSE.
func Gated(kind apigen.TransitionKind) bool {
	return kind == apigen.TransitionKindForward || kind == apigen.TransitionKindSkip || kind == apigen.TransitionKindClose
}

// The gates' names.
const (
	GateAcceptanceCriteria = "ACCEPTANCE_CRITERIA"
	GateChildrenClosed     = "CHILDREN_CLOSED"
	GateChildrenVerified   = "CHILDREN_VERIFIED"
	GateConditionMet       = "CONDITION_MET"
	GatePersonApproval     = "PERSON_APPROVAL"
	GateQualityChecks      = "QUALITY_CHECKS"
)

// GatesOn are the names of the gates that apply to archetype's from → to,
// sorted: what each Java TransitionGate.appliesTo says.
func GatesOn(archetype, from, to string) []string {
	var out []string
	if (archetype == apigen.ArchetypeEpic.String() || archetype == apigen.ArchetypeTicket.String()) && (to == Refined || to == ReadyForDev) {
		out = append(out, GateAcceptanceCriteria)
	}
	if (archetype == apigen.ArchetypeEpic.String() || archetype == apigen.ArchetypeFeature.String()) && IsClose(archetype, from, to) {
		out = append(out, GateChildrenClosed)
	}
	if (archetype == apigen.ArchetypeEpic.String() || archetype == apigen.ArchetypeFeature.String()) && to == Verified && onWalkBefore(from, Verified) {
		out = append(out, GateChildrenVerified)
	}
	if archetype == apigen.ArchetypeTicket.String() && IsClose(archetype, from, to) {
		out = append(out, GateConditionMet)
	}
	if from == Refined && to == ReadyForDev {
		out = append(out, GatePersonApproval)
	}
	if archetype == apigen.ArchetypeTicket.String() && (to == Verifying || to == Verified) && onWalkBefore(from, Verifying) {
		out = append(out, GateQualityChecks)
	}
	sort.Strings(out)
	return out
}

// onWalkBefore: from is a status, not DROPPED, and before mark. Java's
// isAtOrPast reads an issue status as index -1, which is before.
func onWalkBefore(from, mark string) bool {
	return from != "" && from != Dropped && !IsAtOrPast(from, mark)
}

// The dispatch phases.
const (
	PhaseRefine    = "refine"
	PhaseImplement = "implement"
	PhaseVerify    = "verify"
)

var phases = map[string]string{
	Reported: PhaseRefine, ReadyForDev: PhaseImplement, Implementing: PhaseImplement,
	Implemented: PhaseVerify, Verifying: PhaseVerify,
}

var started = map[string]string{ReadyForDev: Implementing, Implemented: Verifying}

// PhaseStartedBy is the phase status starts; "" for none.
func PhaseStartedBy(status string) string { return phases[status] }

// StartedStatusOf is the status a phase run moves status to; "" for none.
func StartedStatusOf(status string) string { return started[status] }

// RunsPhases is true for EPIC and TICKET.
func RunsPhases(archetype string) bool {
	return archetype == apigen.ArchetypeEpic.String() || archetype == apigen.ArchetypeTicket.String()
}

// EndOf is the status phase ends in.
func EndOf(phase string) string {
	seen := false
	for _, s := range Walk {
		starts := phases[s] == phase
		if seen && !starts {
			return s
		}
		seen = seen || starts
	}
	return ""
}

// The shapes of the API, as docs/openapi.yml has them.
type (
	PhaseRun       = apigen.DispatchPhase
	Registry       = apigen.ArchetypeRegistryDocument
	Declared       = apigen.DeclaredArchetype
	LegalMove      = apigen.LegalMove
	DispatchPhases = apigen.DispatchPhases
)

// PhaseRunFrom is the phase archetype runs from status; nil for none.
func PhaseRunFrom(archetype, status string) *PhaseRun {
	if !RunsPhases(archetype) || status == "" {
		return nil
	}
	p := phases[status]
	if p == "" {
		return nil
	}
	run := &PhaseRun{Phase: p, From: status, EndsIn: EndOf(p), Enters: nil}
	if e := started[status]; e != "" {
		run.Enters = &e
	}
	return run
}

// FlowFrom are the phases a press runs from status on, in order.
func FlowFrom(archetype, status string) []PhaseRun {
	out := []PhaseRun{}
	run := PhaseRunFrom(archetype, scheduledByThePress(status))
	for run != nil && len(out) < len(Statuses) {
		out = append(out, *run)
		run = PhaseRunFrom(archetype, scheduledByThePress(run.EndsIn))
	}
	return out
}

func scheduledByThePress(s string) string {
	if s == Refined {
		return ReadyForDev
	}
	return s
}

// Describe is the registry document.
func Describe() Registry {
	doc := Registry{Properties: slices.Clone(Properties), ServerOwned: slices.Clone(ServerOwned), Archetypes: []Declared{}}
	for _, a := range Archetypes {
		s := SpecOf(a)
		legal := slices.Clone(s.LegalStatuses)
		sort.Strings(legal)
		transitions, phases := ojson.New(), ojson.New()
		for _, st := range States(a) {
			moves := []LegalMove{}
			for _, m := range MovesFrom(a, st) {
				lm := LegalMove{To: m.To, Kind: m.Kind}
				if Gated(m.Kind) {
					lm.Gates = GatesOn(a, m.From, m.To)
				}
				moves = append(moves, lm)
			}
			transitions.Set(st, moves)
			if RunsPhases(a) {
				phases.Set(st, DispatchPhases{Next: PhaseRunFrom(a, st), Flow: FlowFrom(a, st)})
			}
		}
		doc.Archetypes = append(doc.Archetypes, Declared{
			Archetype: enum.Of(apigen.ParseArchetype, a), Depth: int32(s.Depth), MayBeRoot: s.MayBeRoot,
			Required: InVocabularyOrder(s.Required), RequiredAtCreate: InVocabularyOrder(s.RequiredAtCreate),
			RequiredOnTransition: RequiredOnTransition(a), Permitted: InVocabularyOrder(s.Permitted),
			LegalStatuses: legal, Transitions: enum.JSON(transitions), Lifecycle: slices.Clone(States(a)), Phases: enum.JSON(phases),
		})
	}
	return doc
}
