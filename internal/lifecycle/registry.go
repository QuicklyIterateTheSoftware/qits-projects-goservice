package lifecycle

import (
	"slices"
	"sort"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

// The registry's properties, in Java EntityProperty's declaration order.
const (
	PropTitle              = "TITLE"
	PropSlug               = "SLUG"
	PropDescription        = "DESCRIPTION"
	PropStatus             = "STATUS"
	PropTicketType         = "TICKET_TYPE"
	PropImpetus            = "IMPETUS"
	PropAssignee           = "ASSIGNEE"
	PropCreatedBy          = "CREATED_BY"
	PropSupersededBy       = "SUPERSEDED_BY"
	PropRepositoryID       = "REPOSITORY_ID"
	PropImplementedAt      = "IMPLEMENTED_AT"
	PropImplementingAt     = "IMPLEMENTING_AT"
	PropAcceptanceCriteria = "ACCEPTANCE_CRITERIA"
	PropRelatedTo          = "RELATED_TO"
)

// Properties are every property in declaration order.
var Properties = []string{
	PropTitle, PropSlug, PropDescription, PropStatus, PropTicketType, PropImpetus, PropAssignee,
	PropCreatedBy, PropSupersededBy, PropRepositoryID, PropImplementedAt, PropImplementingAt,
	PropAcceptanceCriteria, PropRelatedTo,
}

// ServerOwned are the properties no API takes from a caller.
var ServerOwned = []string{PropSlug, PropCreatedBy}

// PropWords is a property in words, as refusals name it: "acceptance criteria".
func PropWords(p string) string { return strings.ReplaceAll(strings.ToLower(p), "_", " ") }

// Spec is one archetype's registry entry (Java ArchetypeSpec).
type Spec struct {
	Archetype        string
	Depth            int
	MayBeRoot        bool
	Required         []string
	RequiredAtCreate []string
	Permitted        []string
	LegalStatuses    []string
}

// Permits is true when the archetype has a slot for p.
func (s Spec) Permits(p string) bool { return slices.Contains(s.Permitted, p) }

var specs = map[string]Spec{
	Epic: {Epic, 0, true, []string{PropTitle}, []string{PropTitle},
		[]string{PropTitle, PropSlug, PropDescription, PropStatus, PropSupersededBy, PropAcceptanceCriteria, PropAssignee},
		Lifecycle},
	Ticket: {Ticket, 0, true, []string{PropTitle, PropTicketType, PropStatus},
		[]string{PropTitle, PropTicketType, PropImpetus, PropStatus},
		[]string{PropTitle, PropSlug, PropDescription, PropStatus, PropTicketType, PropImpetus, PropAssignee, PropCreatedBy, PropAcceptanceCriteria},
		Lifecycle},
	Feature: {Feature, 1, false, []string{PropTitle}, []string{PropTitle},
		[]string{PropTitle, PropSlug, PropDescription, PropStatus, PropImplementedAt, PropImplementingAt},
		Lifecycle},
	Task: {Task, 2, false, []string{PropTitle, PropRepositoryID}, []string{PropTitle, PropRepositoryID},
		[]string{PropTitle, PropSlug, PropDescription, PropStatus, PropRepositoryID, PropImplementedAt, PropImplementingAt},
		Lifecycle},
	Issue: {Issue, 0, true, []string{PropTitle, PropDescription}, []string{PropTitle, PropDescription},
		[]string{PropTitle, PropSlug, PropDescription, PropStatus, PropCreatedBy, PropRelatedTo},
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
func RequiredOnTransition(archetype string) []string {
	s := SpecOf(archetype)
	out := slices.Clone(s.Required)
	if len(s.LegalStatuses) > 0 && !slices.Contains(out, PropStatus) {
		out = append(out, PropStatus)
	}
	return InVocabularyOrder(out)
}

// InVocabularyOrder is ps in Properties order.
func InVocabularyOrder(ps []string) []string {
	out := []string{}
	for _, p := range Properties {
		if slices.Contains(ps, p) {
			out = append(out, p)
		}
	}
	return out
}

// Violation messages (Java ArchetypeViolation.message).

// MissingRequired: "a TICKET requires ticket type, and none was given".
func MissingRequired(archetype, p string) string {
	return "a " + archetype + " requires " + PropWords(p) + ", and none was given"
}

// NotPermitted: "a FEATURE has no assignee".
func NotPermitted(archetype, p string) string {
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
func Validate(archetype string, present map[string]bool, status string, atCreate bool) []string {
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
	if status != "" && s.Permits(PropStatus) && !slices.Contains(s.LegalStatuses, status) {
		out = append(out, IllegalStatus(archetype, status))
	}
	return out
}

// IsDropReference: a supersededBy on a DROPPED row of any archetype with a
// lifecycle is permitted.
func IsDropReference(s Spec, status, p string) bool {
	return p == PropSupersededBy && status == Dropped && len(s.LegalStatuses) > 0
}

// The kinds of move (Java EntityStateMachine.TransitionKind).
const (
	Forward = "FORWARD"
	Skip    = "SKIP"
	Back    = "BACK"
	Close   = "CLOSE"
	Drop    = "DROP"
	Reopen  = "REOPEN"
	Settle  = "SETTLE"
)

// Move is one legal move.
type Move struct {
	From, To, Kind string
}

// Moves are every legal move, grouped by From in the machine's order.
var Moves = []Move{
	{Reported, Refined, Forward}, {Reported, Done, Close}, {Reported, Dropped, Drop},
	{Refined, ReadyForDev, Forward}, {Refined, Reported, Back}, {Refined, Done, Close}, {Refined, Dropped, Drop},
	{ReadyForDev, Implementing, Forward}, {ReadyForDev, Implemented, Skip}, {ReadyForDev, Refined, Back},
	{ReadyForDev, Done, Close}, {ReadyForDev, Dropped, Drop},
	{Implementing, Implemented, Forward}, {Implementing, Done, Close}, {Implementing, Dropped, Drop},
	{Implemented, Verifying, Forward}, {Implemented, Verified, Skip}, {Implemented, Implementing, Back},
	{Implemented, Done, Close}, {Implemented, Dropped, Drop},
	{Verifying, Verified, Forward}, {Verifying, Implemented, Back}, {Verifying, Done, Close}, {Verifying, Dropped, Drop},
	{Verified, Done, Forward}, {Verified, Verifying, Back}, {Verified, Dropped, Drop},
	{Dropped, Reported, Reopen},
	{Open, Resolved, Settle}, {Open, Obsolete, Settle},
}

// Closes is true for the archetypes with CLOSE moves: EPIC, FEATURE, TICKET.
func Closes(archetype string) bool {
	return archetype == Epic || archetype == Feature || archetype == Ticket
}

// MovesFrom are archetype's legal moves out of from.
func MovesFrom(archetype, from string) []Move {
	if (archetype == Issue) != slices.Contains(IssueStates, from) {
		return nil
	}
	var out []Move
	for _, m := range Moves {
		if m.From == from && (m.Kind != Close || Closes(archetype)) {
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
	return ok && m.Kind == Close
}

// Gated is true for the kinds of move gates judge: FORWARD, SKIP, CLOSE.
func Gated(kind string) bool { return kind == Forward || kind == Skip || kind == Close }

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
	if (archetype == Epic || archetype == Ticket) && (to == Refined || to == ReadyForDev) {
		out = append(out, GateAcceptanceCriteria)
	}
	if (archetype == Epic || archetype == Feature) && IsClose(archetype, from, to) {
		out = append(out, GateChildrenClosed)
	}
	if (archetype == Epic || archetype == Feature) && to == Verified && onWalkBefore(from, Verified) {
		out = append(out, GateChildrenVerified)
	}
	if archetype == Ticket && IsClose(archetype, from, to) {
		out = append(out, GateConditionMet)
	}
	if from == Refined && to == ReadyForDev {
		out = append(out, GatePersonApproval)
	}
	if archetype == Ticket && (to == Verifying || to == Verified) && onWalkBefore(from, Verifying) {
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
func RunsPhases(archetype string) bool { return archetype == Epic || archetype == Ticket }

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

// PhaseRun is one phase of the dispatch (Java DispatchPhase on the wire).
type PhaseRun struct {
	Phase  string  `json:"phase"`
	From   string  `json:"from"`
	Enters *string `json:"enters"`
	EndsIn string  `json:"endsIn"`
}

// PhaseRunFrom is the phase archetype runs from status; nil for none.
func PhaseRunFrom(archetype, status string) *PhaseRun {
	if !RunsPhases(archetype) || status == "" {
		return nil
	}
	p := phases[status]
	if p == "" {
		return nil
	}
	run := &PhaseRun{Phase: p, From: status, EndsIn: EndOf(p)}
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

// Registry is the document GET /work/archetypes serves (Java
// ArchetypeRegistryDocument).
type Registry struct {
	Properties  []string   `json:"properties"`
	ServerOwned []string   `json:"serverOwned"`
	Archetypes  []Declared `json:"archetypes"`
}

// Declared is one archetype in the registry document.
type Declared struct {
	Archetype            string     `json:"archetype"`
	Depth                int        `json:"depth"`
	MayBeRoot            bool       `json:"mayBeRoot"`
	Required             []string   `json:"required"`
	RequiredAtCreate     []string   `json:"requiredAtCreate"`
	RequiredOnTransition []string   `json:"requiredOnTransition"`
	Permitted            []string   `json:"permitted"`
	LegalStatuses        []string   `json:"legalStatuses"`
	Transitions          *ojson.Map `json:"transitions"`
	Lifecycle            []string   `json:"lifecycle"`
	Phases               *ojson.Map `json:"phases"`
}

// LegalMove is one move in the registry document.
type LegalMove struct {
	To    string   `json:"to"`
	Kind  string   `json:"kind"`
	Gates []string `json:"gates,omitempty"`
}

// DispatchPhases are a status's next phase and the flow from it.
type DispatchPhases struct {
	Next *PhaseRun  `json:"next"`
	Flow []PhaseRun `json:"flow"`
}

// Describe is the registry document.
func Describe() Registry {
	doc := Registry{Properties: Properties, ServerOwned: ServerOwned}
	for _, a := range Archetypes {
		s := SpecOf(a)
		legal := slices.Clone(s.LegalStatuses)
		sort.Strings(legal)
		d := Declared{
			Archetype: a, Depth: s.Depth, MayBeRoot: s.MayBeRoot,
			Required: InVocabularyOrder(s.Required), RequiredAtCreate: InVocabularyOrder(s.RequiredAtCreate),
			RequiredOnTransition: RequiredOnTransition(a), Permitted: InVocabularyOrder(s.Permitted),
			LegalStatuses: legal, Transitions: ojson.New(), Lifecycle: slices.Clone(States(a)), Phases: ojson.New(),
		}
		for _, st := range States(a) {
			moves := []LegalMove{}
			for _, m := range MovesFrom(a, st) {
				lm := LegalMove{To: m.To, Kind: m.Kind}
				if Gated(m.Kind) {
					lm.Gates = GatesOn(a, m.From, m.To)
				}
				moves = append(moves, lm)
			}
			d.Transitions.Set(st, moves)
			if RunsPhases(a) {
				d.Phases.Set(st, DispatchPhases{Next: PhaseRunFrom(a, st), Flow: FlowFrom(a, st)})
			}
		}
		doc.Archetypes = append(doc.Archetypes, d)
	}
	return doc
}
