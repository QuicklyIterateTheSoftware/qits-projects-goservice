package contracts_test

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

// The states whose requests publish what the listeners of other services read and no other
// recording has (qits-5244): a member that is null is left out of an event, and an empty list
// shows no entry.

// namesYML is a project.yml with two name sources.
const namesYML = `names:
  - application: contract-names
    path: /contract-names/api/names
  - application: contract-service
    path: /contract-service/api/names
`

// projectYML puts content into the wrapper of the project slug, as its project.yml.
func (b *backend) projectYML(slug, content string) {
	wrapper := githost.WrapperName(slug)
	b.githost.Files = map[string]string{slug + "/" + wrapper + " " + projects.ConfigPath: content}
}

func init() {
	for slug, setup := range map[string]stateSetup{
		"a-project-slug-whose-wrapper-states-name-sources": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			slug := "contract-" + tok
			b.projectYML(slug, namesYML)
			return seeded{params("slug", slug), []string{tok}}
		},
		// The project is older than its name sources: the reconcile finds them.
		"a-project-whose-wrapper-states-name-sources": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.projectYML(p.slug, namesYML)
			return seeded{params("projectId", p.id, "slug", p.slug), []string{tok}}
		},
		// The agent developer holds the ticket, another ticket needs it, and that one's agent
		// asks on its thread. The other requests are a person's whose name the idp knows.
		"an-implementing-ticket-an-agent-holds-and-another-needs": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.env.Deps.Assignees = testkit.NewHolders(personName).AddAgents("developer", "replacement").Directory()
			held := b.fullTicket(p, "Shared work-id renderer", "Every list renders work ids in its own way.", nil,
				"IMPROVEMENT", str("developer"))
			b.walk(held, "IMPLEMENTING")
			waiting := b.ticket(p, "Render work ids in the list")
			b.patch(waiting, map[string]any{"needs": []map[string]any{{"item": held.qid, "status": "VERIFIED"}}})
			asker := testkit.HolderID("contract-asker")
			b.agents.Works = map[string]string{asker: waiting.id}
			agent := b.env.Idp.MintClaims(t, map[string]any{"sub": "tok-workspace-agent-contract", "project": p.id,
				"agent": asker, "context_kind": "workspace"}, "qits:agent")
			return seeded{params("projectId", p.id, "qualifiedId", held.qid, "ticketId", held.id,
				"waitingQualifiedId", waiting.qid, "waitingTicketId", waiting.id,
				"agentId", testkit.HolderID("developer"), "replacementAgentId", testkit.HolderID("replacement"),
				"authorization", "Bearer "+b.as(personName), "agentAuthorization", "Bearer "+agent), []string{tok}}
		},
	} {
		if _, taken := stateSetups[slug]; taken {
			panic("two setups of the state " + slug)
		}
		stateSetups[slug] = setup
	}
}
