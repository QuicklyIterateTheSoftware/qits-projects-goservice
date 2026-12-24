package work

import (
	"context"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The texts below are Java PhasePrompts', word for word: an agent reads the
// same instruction whichever service starts its phase.

// flowBriefPointer opens every phase turn (Java PhasePrompts.FLOW_BRIEF_POINTER).
const flowBriefPointer = "Run `qits help guide` first: the platform's brief on how work moves through it — branch per" +
	" work item, release request per repository, the quality gates, the transitions, and when" +
	" the workspace is resolved."

// verifyLeavesDone closes the verify turn of a ticket (Java
// PhasePrompts.TICKET_DONE_IS_THE_PLATFORMS).
const verifyLeavesDone = "Do not move it to DONE: the platform does, once the workspace's wrapper release request is" +
	" finalized, or about 15 minutes after VERIFIED when no wrapper branch or request" +
	" exists."

// guideVariant is the guide an agent's turn points at (Java
// DevelopmentGuideDefaults.AGENT).
const guideVariant = "agent"

// phaseOf is the phase e's status starts; "" for none (Java
// PhasePrompts.phaseOf).
func phaseOf(e store.Entity) string {
	if e.Status == "" || lifecycle.RunsNoPhase(e.Archetype) {
		return ""
	}
	return lifecycle.PhaseStartedBy(e.Status)
}

// hashNote is Java DeskBrief.hashNote.
func hashNote(hash string) string {
	return "Its guide-hash is " + hash + ": re-read the guide only when that differs from the hash you last read."
}

// phaseTurn is the instruction that starts phase on e (Java
// PhasePrompts.render); qualifiedID "" names none. e is an epic or a
// ticket.
func phaseTurn(e store.Entity, phase, qualifiedID, hash string) string {
	var turn string
	if e.Archetype == apigen.ArchetypeTicket.String() {
		switch phase {
		case lifecycle.PhaseRefine:
			turn = refineTicket(e, qualifiedID)
		case lifecycle.PhaseImplement:
			turn = implementTicket(e, qualifiedID)
		default:
			turn = verifyTicket(e, qualifiedID)
		}
	} else {
		switch phase {
		case lifecycle.PhaseRefine:
			turn = refineEpic(e, qualifiedID)
		case lifecycle.PhaseImplement:
			turn = implementEpic(e, qualifiedID)
		default:
			turn = verifyEpic(e, qualifiedID)
		}
	}
	return flowBriefPointer + " " + hashNote(hash) + " " + turn
}

// java is s as Java writes a string into text: "null" for nil.
func java(s *string) string {
	if s == nil {
		return "null"
	}
	return *s
}

func named(q string) string {
	if q == "" {
		return ""
	}
	return q + ", "
}

func commitSubjects(q string) string {
	if q == "" {
		return ""
	}
	return " Each commit subject names the work: term(" + q + "): message, e.g. feat(" + q + "): add the export."
}

// withApprover is e with the name of the person who pre-approved it, for a
// text; not to be stored.
func (s Service) withApprover(ctx context.Context, e store.Entity) store.Entity {
	if e.PreApprovedBy != nil {
		who := s.personShown(ctx, *e.PreApprovedBy)
		e.PreApprovedBy = &who
	}
	return e
}

func afterRefined(e store.Entity, waits string) string {
	if e.PreApprovedBy == nil {
		return waits
	}
	return ". " + *e.PreApprovedBy + " pre-approved it: the platform schedules it; implement here."
}

func ticketHead(verb string, e store.Entity, q string) string {
	return verb + " ticket \"" + e.Title + "\" (" + java(e.TicketType) + ", " + named(q) + "slug " + e.Slug +
		", id " + e.ID + ")."
}

func epicHead(verb string, e store.Entity, q string) string {
	return verb + " epic \"" + e.Title + "\" (" + named(q) + "slug " + e.Slug + ", id " + e.ID + ")."
}

func refineTicket(e store.Entity, q string) string {
	return ticketHead("Refine", e, q) +
		" Read it with work_details: the impetus is the report and the thread is the rest." +
		" Investigate past the impetus. For a BUG, find the root cause and a reproduction. For an" +
		" IMPROVEMENT, make the case against what the code does now. For a MAINTENANCE ticket," +
		" find why its named run failed. Write the result into the ticket's description with" +
		" work_update. Use work_dossier_put only for what prose cannot hold. Write its" +
		" acceptanceCriteria with work_update: short checkable statements, each one line, at most" +
		" one '.', fewer than 20 spaces. Do not implement anything: the implement phase is a" +
		" separate session that starts from what you write. When someone else could implement" +
		" from the ticket alone, move it to " + lifecycle.EndOf(lifecycle.PhaseRefine) + " with work_status" +
		afterRefined(e, ". That ends this run: a person schedules it next.") +
		" If you cannot get there, call work_block with what is missing."
}

func implementTicket(e store.Entity, q string) string {
	return ticketHead("Implement", e, q) +
		" Read it with work_details: its description, plus any dossier page it points at, is" +
		" the brief. Comment with work_comment_create as the work goes. If the brief turns out" +
		" wrong, say so on the thread and do not rewrite it. Done means released and deployed," +
		" not merged and not green." +
		commitSubjects(q) +
		" Do not integrate the workspace, because verification runs here" +
		" next. Once the change is live, move it to " + lifecycle.EndOf(lifecycle.PhaseImplement) +
		" with work_status. If you cannot get" +
		" there, call work_block with what is missing."
}

func verifyTicket(e store.Entity, q string) string {
	return ticketHead("Verify", e, q) +
		" Read it with work_details, then check on the live platform that what it reported no" +
		" longer occurs and that each acceptance criterion holds. Fall back to reading the" +
		" change only if the situation cannot be reproduced on demand. If something fails, fix" +
		" it on this branch, release it and verify again live; leave the status where it is" +
		" meanwhile. Say on the thread with work_comment_create which of the two you did, what" +
		" you found and what you fixed. If it holds, move it to " + lifecycle.EndOf(lifecycle.PhaseVerify) +
		" with work_status. " + verifyLeavesDone + " Call work_block only for what" +
		" you cannot resolve yourself: a person's decision, a door your credential cannot open, or" +
		" a defect in someone else's unreleased work."
}

func refineEpic(e store.Entity, q string) string {
	return epicHead("Refine", e, q) +
		" Read it and its dossier (work_details, work_dossier_list) and investigate the code" +
		" it touches. Make the description argue the change (work_update). Break the work into" +
		" features and tasks (work_create), each task naming one repository and its needs." +
		" Put paths, names and exact values in the dossier" +
		" (work_dossier_put). Record decisions and open questions on its thread with" +
		" work_comment_create. Do not implement anything: the implement phase is a separate" +
		" session that starts from what you write. Write its acceptanceCriteria with work_update:" +
		" short checkable statements, each one line, at most one '.', fewer than 20 spaces. When" +
		" every task could be built from the epic alone, move it to " + lifecycle.EndOf(lifecycle.PhaseRefine) +
		" with work_status, which freezes the scope" +
		afterRefined(e, " and ends this run: a person schedules it next.") +
		" If you cannot get there, call work_block with what is missing."
}

func implementEpic(e store.Entity, q string) string {
	return epicHead("Implement", e, q) +
		" Read it with work_details: its tree and dossier are the brief. Both are read-only now:" +
		" record progress and corrections on its thread with work_comment_create as the work" +
		" goes. Work the tasks in needs order, each only once its needs are met:" +
		" work_update its implementingAt to now when you" +
		" start one, and its implementedAt as it lands; each moves its status. Landed means" +
		" released and deployed, through a release request per repository, not merged and not" +
		" green. Verify a task on its own: once it is live, move it to VERIFIED (work_status)." +
		commitSubjects(q) +
		" Do not integrate the" +
		" workspace: verification runs here next. When every task is marked, move the" +
		" epic to " + lifecycle.EndOf(lifecycle.PhaseImplement) +
		" with work_status, carrying any unmarked task to IMPLEMENTED. If you cannot get" +
		" there, call work_block with what is missing."
}

func verifyEpic(e store.Entity, q string) string {
	return epicHead("Verify", e, q) +
		" Read it with work_details, then check on the live platform, feature by feature, that" +
		" what it promised holds and that each acceptance criterion holds. Fall back to reading" +
		" the change only if a behaviour cannot be reproduced on demand. If something fails, fix" +
		" it on this branch, release it and verify again live; leave the status where it is" +
		" meanwhile. Record on its thread with work_comment_create what you confirmed and how," +
		" what you found and what you fixed. Move each task to VERIFIED (work_status) once" +
		" you confirm it live, then each feature once its tasks are, then the epic to " +
		lifecycle.EndOf(lifecycle.PhaseVerify) +
		" with work_status; closing is a person's move. The epic's move is refused while any" +
		" piece under it is open. Call work_block only for what you cannot" +
		" resolve yourself: a person's decision, a door your credential cannot open, or a defect" +
		" in someone else's unreleased work."
}
