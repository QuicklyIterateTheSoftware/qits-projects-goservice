package events_test

import (
	"testing"

	"qits.wohlben.eu/qits-eventstream-golib/eventrule"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
)

// Every event of this service, and who acts on it (qits-5566). "The web app" reads the page that shows it
// again; every one can also be waited for with `qits wait --event`.
func TestWhatMayGoOnQitsEvents(t *testing.T) {
	const apigen = "../apigen"
	// The phases of a work item. Each is a step a person or an agent takes, and hands the item on.
	phases := map[string]string{
		"IMPLEMENTING": "somebody took the item: its agent begins, and nobody else takes it",
		"VERIFYING":    "the item is built: its agent is asked to verify it",
	}
	idea := eventrule.Event{Kind: eventrule.Change, ActedOnBy: "the web app alone, for whoever has the ideas open",
		States: eventrule.ValuesOf(t, apigen, "IdeaStatus"),
		Although: map[string]string{
			"QUEUED": "where a person put the idea, not a queue that something runs through",
		}}
	const projects = "qits-dns, qits-certificates and qits-deployments, which keep a copy of the projects"
	eventrule.Check(t, events.Keeps, map[string]eventrule.Event{
		events.NameProjectCreated: {Kind: eventrule.Change, ActedOnBy: projects},
		events.NameProjectChanged: {Kind: eventrule.Change, ActedOnBy: projects},
		events.NameProjectDeleted: {Kind: eventrule.Change, ActedOnBy: projects},
		events.NameEntityCreated:  {Kind: eventrule.Change, ActedOnBy: "the web app, which shows a new item or issue", States: lifecycle.Statuses, Although: phases},
		events.NameEntityAssigned: {Kind: eventrule.Request, ActedOnBy: "qits-workspaces, which tells the agents; the CLI's ad-hoc agents; the web app",
			States: lifecycle.Statuses, Although: phases},
		events.NameEntityTransitioned: {Kind: eventrule.Outcome, ActedOnBy: "the desk's triggers here, the agents that qits-workspaces tells, waits, the web app",
			States: lifecycle.Statuses, Although: phases},
		events.NameWorkNeedMet: {Kind: eventrule.Request, ActedOnBy: "waits of agents: the item can go on; the web app"},
		events.NameEntityBlockChanged: {Kind: eventrule.Request, ActedOnBy: "qits-workspaces, which tells the agents; the CLI's ad-hoc agents; the web app",
			States: lifecycle.Statuses, Although: phases},
		events.NameEntityCommented: {Kind: eventrule.Request, ActedOnBy: "the desk's triggers here; qits-workspaces, which tells the item's agent"},
		events.NameIdeaCreated:     idea,
		events.NameIdeaUpdated:     idea,
		events.NameIdeaArchived:    idea,
		events.NameIdeaUnarchived:  idea,
		events.NamePitchChanged:    {Kind: eventrule.Outcome, ActedOnBy: "a person in the UI builder, who looks at the new version", States: []string{"CREATED", "VERSION_ADDED", "ARCHIVED"}},
		events.NameRefinementRoomChanged: {Kind: eventrule.Tolerated, ActedOnBy: "nobody but the open page of the room, which reads that part of it again",
			States: []string{"ROOM", "SESSION", "CHAT", "DRAFT", "IMAGES", "DESIGNS"}},
		events.NameNamedAgentStateChanged: {Kind: eventrule.Tolerated, ActedOnBy: "nobody but the agent's open dialog in the web app",
			States: eventrule.ValuesOf(t, apigen, "NamedAgentState"),
			Although: map[string]string{
				"STARTING": "a state in between from before the rule: only the web app reads it",
				"BUSY":     "a state in between from before the rule: only the web app reads it",
				"IDLE":     "a state in between from before the rule: only the web app reads it",
			}},
	})
}
