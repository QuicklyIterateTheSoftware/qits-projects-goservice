// Package lifecycle is the work items' static rules, the Java service's
// Archetype, EntityStatus, EntityProperty, Archetypes (the registry),
// EntityStateMachine, NeedRule and the transition gates' scopes. It reads no
// data; the work APIs and the status moves both build on it.
package lifecycle

import (
	"slices"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
)

// Archetypes are every archetype in declaration order.
var Archetypes = []string{apigen.ArchetypeEpic.String(), apigen.ArchetypeTicket.String(), apigen.ArchetypeFeature.String(), apigen.ArchetypeTask.String(), apigen.ArchetypeIssue.String()}

// The statuses, in Java's declaration order.
const (
	Reported     = "REPORTED"
	Refined      = "REFINED"
	ReadyForDev  = "READY_FOR_DEV"
	Implementing = "IMPLEMENTING"
	Implemented  = "IMPLEMENTED"
	Verifying    = "VERIFYING"
	Verified     = "VERIFIED"
	Done         = "DONE"
	Dropped      = "DROPPED"
	Open         = "OPEN"
	Resolved     = "RESOLVED"
	Obsolete     = "OBSOLETE"
)

// Walk is the forward lifecycle.
var Walk = []string{Reported, Refined, ReadyForDev, Implementing, Implemented, Verifying, Verified, Done}

// Lifecycle is the walk and DROPPED: the statuses of every archetype but
// ISSUE.
var Lifecycle = append(slices.Clone(Walk), Dropped)

// IssueStates are an issue's statuses.
var IssueStates = []string{Open, Resolved, Obsolete}

// Statuses are every status in declaration order.
var Statuses = append(slices.Clone(Lifecycle), IssueStates...)

// The ticket types.
var TicketTypes = []string{"BUG", "IMPROVEMENT", "MAINTENANCE"}

// Tags are the closed tag vocabulary.
var Tags = []string{apigen.WorkTagReservedForHuman.String(), apigen.WorkTagCondition.String()}

// Outcomes are why a DROPPED item was closed.
var Outcomes = []string{"DUPLICATE", "RESOLVED_ELSEWHERE", "SUPERSEDED", "OBSOLETE", "INVALID", "WONT_DO"}

// OutcomeNamesSuccessor is true for the outcomes that name a supersededBy.
func OutcomeNamesSuccessor(o string) bool {
	return o == "DUPLICATE" || o == "RESOLVED_ELSEWHERE" || o == "SUPERSEDED"
}

// ParseTag reads a tag loosely: any case, kebab or snake (Java WorkTag.parse).
func ParseTag(word string) (string, bool) {
	w := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(word), "-", "_"))
	return w, w != "" && slices.Contains(Tags, w)
}

// OrderTags is tags without repeats in vocabulary order.
func OrderTags(tags []string) []string {
	out := []string{}
	for _, t := range Tags {
		if slices.Contains(tags, t) {
			out = append(out, t)
		}
	}
	return out
}

// ParseOutcome reads an outcome in any case.
func ParseOutcome(word string) (string, bool) {
	w := strings.ToUpper(strings.TrimSpace(word))
	return w, w != "" && slices.Contains(Outcomes, w)
}

// IsArchetype is true for one of the five words.
func IsArchetype(w string) bool { return slices.Contains(Archetypes, w) }

// IsStatus is true for one of the twelve words.
func IsStatus(w string) bool { return slices.Contains(Statuses, w) }

// Noun is the word a refusal names a row of archetype by: "Epic".
func Noun(archetype string) string {
	if archetype == "" {
		return ""
	}
	return archetype[:1] + strings.ToLower(archetype[1:])
}

// Article is "an" before a vowel, else "a".
func Article(word string) string {
	if word != "" && strings.ContainsRune("AEIOUaeiou", rune(word[0])) {
		return "an"
	}
	return "a"
}

// ParentKind is the archetype a FEATURE or TASK hangs under; "" for a root.
func ParentKind(archetype string) string {
	switch archetype {
	case apigen.ArchetypeFeature.String():
		return apigen.ArchetypeEpic.String()
	case apigen.ArchetypeTask.String():
		return apigen.ArchetypeFeature.String()
	}
	return ""
}

// ChildKind is the archetype that hangs under archetype; "" for none.
func ChildKind(archetype string) string {
	switch archetype {
	case apigen.ArchetypeEpic.String():
		return apigen.ArchetypeFeature.String()
	case apigen.ArchetypeFeature.String():
		return apigen.ArchetypeTask.String()
	}
	return ""
}

// FreezeOwner is the archetype whose status freezes archetype's scope: the
// epic for EPIC, FEATURE and TASK; none for TICKET and ISSUE.
func FreezeOwner(archetype string) string {
	switch archetype {
	case apigen.ArchetypeEpic.String(), apigen.ArchetypeFeature.String(), apigen.ArchetypeTask.String():
		return apigen.ArchetypeEpic.String()
	}
	return ""
}

// IsPlanPiece is true for FEATURE and TASK.
func IsPlanPiece(archetype string) bool {
	return archetype == apigen.ArchetypeFeature.String() || archetype == apigen.ArchetypeTask.String()
}

// RunsNoPhase is true for FEATURE, TASK and ISSUE: they carry no block.
func RunsNoPhase(archetype string) bool {
	return IsPlanPiece(archetype) || archetype == apigen.ArchetypeIssue.String()
}

// HasNeeds is true for the archetypes that may need something. An issue needs
// nothing, but it can be needed (NeedableAt).
func HasNeeds(archetype string) bool {
	return archetype != apigen.ArchetypeIssue.String() && IsArchetype(archetype)
}

// HasErrorIssue is true for TICKET alone.
func HasErrorIssue(archetype string) bool { return archetype == apigen.ArchetypeTicket.String() }

// IssueDescriptionLimit is an issue description's most code points.
const IssueDescriptionLimit = 280

// Text field upper limits in UTF-8 code points (qits-5882).
const (
	ImpetusLimit     = 16384
	DescriptionLimit = 65536
	CommentBodyLimit = 32768
)

// States are archetype's statuses.
func States(archetype string) []string {
	if archetype == apigen.ArchetypeIssue.String() {
		return IssueStates
	}
	return Lifecycle
}

// Initial is archetype's first status.
func Initial(archetype string) string { return States(archetype)[0] }

// IsTerminal is true for DONE, RESOLVED and OBSOLETE.
func IsTerminal(status string) bool {
	return status == Done || status == Resolved || status == Obsolete
}

// Finality is the sentence a refusal of a terminal status ends with.
func Finality(terminal string) string {
	return terminal + " is final and has no exits — a follow-up is a new ticket or epic, which may refer to the " +
		strings.ToLower(terminal) + " one"
}

// WalkIndex is status's place on the walk, -1 off it.
func WalkIndex(status string) int { return slices.Index(Walk, status) }

// IsAtOrPast is true when status is at or past mark on the walk; mark must
// be on the walk.
func IsAtOrPast(status, mark string) bool { return WalkIndex(status) >= WalkIndex(mark) }

// NeedReached is Java NeedRule.reached: a DROPPED side is met only by
// itself, and so is an issue's RESOLVED (qits-5419); otherwise current must be
// at or past wanted on the walk.
func NeedReached(current, wanted string) bool {
	if current == "" || wanted == "" {
		return false
	}
	if current == Dropped || wanted == Dropped || wanted == Resolved {
		return current == wanted
	}
	at, want := WalkIndex(current), WalkIndex(wanted)
	return at >= 0 && want >= 0 && at >= want
}

// Needable are the statuses a need may name: the walk and DROPPED, and an
// issue's RESOLVED.
var Needable = append(slices.Clone(Lifecycle), Resolved)

// NeedableAt are the statuses a need of an item of archetype may name. An issue
// is needed at RESOLVED alone: at OBSOLETE nobody answered it.
func NeedableAt(archetype string) []string {
	if archetype == apigen.ArchetypeIssue.String() {
		return []string{Resolved}
	}
	return Lifecycle
}

// NeedImpossible: an item of archetype at current reaches wanted no more — an
// OBSOLETE issue, or a DROPPED item needed at any other status than DROPPED.
// Reopening a DROPPED item makes the need open (or met) again.
func NeedImpossible(archetype, current, wanted string) bool {
	if archetype == apigen.ArchetypeIssue.String() && current == Obsolete {
		return true
	}
	return current == Dropped && wanted != "" && wanted != Dropped
}
