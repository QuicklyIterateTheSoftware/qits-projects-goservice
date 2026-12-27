// Package access holds the checks a role alone cannot make, shared by every
// API that makes them (Java EntitiesAgentAccess). Each answers nil or the
// Java refusal.
package access

import (
	"net/http"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
)

// wider are the roles that free an agent from its project (Java
// EntitiesAgentAccess.WIDER).
var wider = []string{caller.Admin, caller.AdminAgent, caller.System}

// RequireProject: an agent or the desk bound to a project reaches only its
// own project's rows (Java EntitiesAgentAccess.requireProject). The platform's
// desk covers every project (caller.IsPlatformDesk), here and below. Java uses
// it for reads too (pitches); the message speaks of writing either way. An
// agent without the project claim passes nowhere here, nor does the platform's
// UI builder outside its project: RequireRead, RequireComment, RequireCreate and
// Items.Allow let them do what they may.
func RequireProject(c caller.Caller, projectID string) error {
	bound := c.IsBoundAgent(wider...) || c.IsDesk()
	if bound && !c.CoversProject(projectID) {
		if c.IsDesk() {
			return app.Errorf(http.StatusForbidden, "The delivery desk may write only the entities of its own project.")
		}
		return app.Errorf(http.StatusForbidden, "An agent may write only the entities of its own project.")
	}
	return nil
}

// RequireRead: the caller reads what belongs to the project. An agent without
// the project claim reads in every project (qits-5427), and so does the
// platform's UI builder (caller.IsPlatformNamedAgent, qits-5404), here and in
// the three below.
func RequireRead(c caller.Caller, projectID string) error { return requireAnywhere(c, projectID) }

// RequireComment: the caller comments on an item of the project. An agent
// without the project claim comments in every project.
func RequireComment(c caller.Caller, projectID string) error { return requireAnywhere(c, projectID) }

// RequireCreate: the caller adds something of its own to the project: an item
// below no parent, an image, a pitch. An agent without the project claim does
// in every project.
func RequireCreate(c caller.Caller, projectID string) error { return requireAnywhere(c, projectID) }

func requireAnywhere(c caller.Caller, projectID string) error {
	if everywhere(c) {
		return nil
	}
	return RequireProject(c, projectID)
}

// everywhere: an agent that reads and adds in every project.
func everywhere(c caller.Caller) bool { return c.IsFreeAgent() || c.IsPlatformNamedAgent() }

// RequireCallerRead is RequireCallerProject for a door that only reads: an
// agent without the project claim passes in every project.
func RequireCallerRead(c caller.Caller, projectID string) error {
	if everywhere(c) {
		return nil
	}
	return RequireCallerProject(c, projectID)
}

// RequireDeskProject: a delivery desk acts only in its own project, the
// platform's desk in every one (Java
// ProjectController.requireDeskProject). Read the project first, so an
// unknown id is a 404 before this 403.
func RequireDeskProject(c interface {
	IsDesk() bool
	CoversProject(string) bool
}, projectID string) error {
	if c.IsDesk() && !c.CoversProject(projectID) {
		return app.Errorf(http.StatusForbidden, "The delivery desk may act only in its own project, and this belongs to another.")
	}
	return nil
}

// RequireCallerProject binds every caller that does not reach every project
// (qits:admin, qits:admin-agent, qits:system) to its token's project claim:
// an agent, the desk, and a qits:desk-admin token whether or not it carries
// qits:desk (Java AgentAccess.requireCallerProject, qits-3454). The desk's
// own doors ask it. The caller reads the project first where an unknown id
// must stay a 404.
func RequireCallerProject(c caller.Caller, projectID string) error {
	if c.IsPlatformWide() {
		return nil
	}
	if err := RequireDeskProject(c, projectID); err != nil {
		return err
	}
	if !c.CoversProject(projectID) {
		return app.Errorf(http.StatusForbidden, "This token may act only in its own project, and this belongs to another.")
	}
	return nil
}

// RequireIdeaWriter: a plain agent may not link work to an idea (Java
// EntitiesAgentAccess.requireIdeaWriter).
func RequireIdeaWriter(c caller.Caller) error {
	if c.IsBoundAgent(wider...) && !c.HasAny(caller.Desk, caller.DeskAdmin) {
		return app.Errorf(http.StatusForbidden, "An agent may not link work to an idea (inspiredBy): file the work without it and ask"+
			" the delivery desk (@desk) to link the idea. Only the delivery desk and admins"+
			" write ideas.")
	}
	return nil
}

// RequireEntity: a token bound to one entity (a refinement room's own token
// carries the entity claim) reaches only that entity's refinement (Java
// EntitiesAgentAccess.requireEntity). It applies whatever roles the caller
// holds; a token without the claim passes. The claim names the entity by its id
// or by its qualified id, "" when it has none (qits-4935).
func RequireEntity(c caller.Caller, entityID, qualifiedID string) error {
	if bound, ok := c.BoundEntity(); ok && bound != entityID && !strings.EqualFold(bound, qualifiedID) {
		return app.Errorf(http.StatusForbidden, "This credential is bound to entity %s and may not reach the refinement of entity %s.",
			bound, entityID)
	}
	return nil
}

// SeesEntity is RequireEntity answered rather than refused: the filter of a
// list of refinements (Java EntitiesAgentAccess.seesEntity).
func SeesEntity(c caller.Caller, entityID, qualifiedID string) bool {
	return RequireEntity(c, entityID, qualifiedID) == nil
}
