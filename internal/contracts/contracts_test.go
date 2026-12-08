// Package contracts_test holds this service to the platform's contract
// tooling (qits-integrations-golib contracts): the OpenAPI document, this
// service's own consumer pacts and the call guard. The service declares;
// the library does the work.
//
// golden_test.go replays the Java service's golden masters of the served
// operations. Not here yet: the verification of the consumers' pacts
// (provider qits-projects-service), which needs the library to verify only
// the interactions of served operations.
package contracts_test

import (
	"testing"

	eventsgoldenmasters "qits.wohlben.eu/qits-events-golden-masters"
	"qits.wohlben.eu/qits-eventstream-golib"
	idpgoldenmasters "qits.wohlben.eu/qits-idp-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/docs"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

func TestMain(m *testing.M) { testkit.Main(m) }

// TestOpenAPI keeps the OpenAPI document in step with the routes.
func TestOpenAPI(t *testing.T) {
	env := testkit.Start(t)
	contracts.CheckOpenAPI(t, contracts.OpenAPIOptions{
		File:     docs.OpenAPIFile,
		Register: func(m contracts.Mux) { env.Register(app.Mux(m)) },
	})
}

// ownPacts are this service's calls to other services, built from the
// providers' golden masters (their modules in go.mod): the platform
// libraries' kits, and the calls to qits-idp's tokens API.
func ownPacts(t *testing.T) []contracts.ConsumerPact {
	return []contracts.ConsumerPact{
		contracts.IdpPact(t, idpgoldenmasters.FS, contracts.IdpCalls{Discover: auth.PactDiscover, JWKS: auth.PactJWKS, Mint: auth.PactMint}),
		contracts.EventsPact(t, eventsgoldenmasters.FS, contracts.EventsCalls{Publish: eventstream.PactPublish, Body: eventstream.PactEventBody,
			Newest: eventstream.PactNewest, After: eventstream.PactAfter, PageSize: eventstream.PactPageSize,
			Listeners: []contracts.CatchUpListener{{ConsumerID: work.WrapperEndingsConsumer, Names: []string{"BranchDeliveryChanged"}},
				{ConsumerID: desktriggers.ConsumerID, Names: []string{"DeskWaitClosed", "shadow.EntityTransitioned",
					"shadow.EntityCommented", "TargetOomKilled", "AgentWaitClosed", "AgentObsolete", "AgentRemoved"}},
				{ConsumerID: desk.LeaseConsumerID, Names: []string{"TargetLeaseChanged"}}}}),
		idpTokensPact(t),
		systemLeasesPact(t),
	}
}

func TestOwnPacts(t *testing.T) {
	for _, p := range ownPacts(t) {
		p.Run(t)
	}
}

// TestEveryCallHasAPact fails when the code makes a call no pact covers.
func TestEveryCallHasAPact(t *testing.T) {
	contracts.Guard(t, contracts.GuardOptions{Pacts: ownPacts(t), Excluded: map[string]string{
		"internal/githost.Client.do": "the calls to the githost (a repository row, a project's repositories, a file; " +
			"qits-3390, qits-3391): qits-githost-goservice publishes its golden masters for maven and npm only, so no " +
			"Go pact can be built from them; adding go to its golden-masters.packages lets a pact replace this",
		"internal/workspaces.Client.do": "the calls to qits-workspaces (the agents of work items, an agent's work item, " +
			"an agent turn, a work item's new state; qits-3391; the dispatch of an agent and the turn it is handed, qits-3396): qits-workspaces publishes no golden masters for go, so " +
			"no Go pact can be built from them; adding go to its golden-masters.packages lets a pact replace this",
		"internal/daemon.Host.call": "the calls to a desk's daemon through its tunnel (front-desk/prompt, " +
			"front-desk/last-answer, named-agents and an agent's prompt and last answer; qits-3395): " +
			"qits-projects-daemon publishes its golden masters for maven and npm only, so no Go pact can be built " +
			"from them; adding go to its golden-masters.packages lets a pact replace this",
	}})
}
