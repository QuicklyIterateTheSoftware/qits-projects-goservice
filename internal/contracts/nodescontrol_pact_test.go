package contracts_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	nodescontrolgm "qits.wohlben.eu/qits-projects-goservice/internal/contracts/foreign/nodescontrol"
	"qits.wohlben.eu/qits-projects-goservice/internal/nodescontrol"
)

// nodesControl are the golden masters of the nodes control service.
func nodesControl(t *testing.T) *contracts.GoldenMasters {
	return contracts.MustReadGoldenMasters(t, nodescontrolgm.FS, "nodes-control-goservice")
}

// nodesControlPact is this service's calls to the nodes control service, from
// its golden masters: whether a suggested direct connection is still open
// before the desk is told of it (qits-4986), and which nodes are in maintenance,
// for the desk's opening (nodes-144). A list's values are bound by type
// only (the library's Exact takes no array), so the words of the state are not.
func nodesControlPact(t *testing.T) contracts.ConsumerPact {
	row := func(state, want string, consumes ...string) contracts.GoldenRow {
		return contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: state,
			OperationID: "listSuggestions", Client: "internal/nodescontrol.Client.get",
			RequestHeaders: map[string]string{"Authorization": "{authorization}"}, Consumes: consumes,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				got, err := nodescontrol.New(base, stateBearer(op.Params["authorization"])).SuggestionStates(ctx)
				if err == nil && got[op.Params["suggestion"]] != want {
					err = fmt.Errorf("the suggestions read %+v, want %q", got, want)
				}
				return err
			}}
	}
	return nodesControl(t).Pact(t, "qits-projects-goservice", nil,
		row("a suggested direct connection, asked by an admin", "open", "$[*].id", "$[*].state"),
		row("a suggestion that was accepted, asked by an admin", "accepted", "$[*].id", "$[*].state"),
		row("no nodes, asked by an admin", "", "$"),
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "a node in maintenance, asked by an admin",
			OperationID: "listNodes", Client: "internal/nodescontrol.Client.get",
			RequestHeaders: map[string]string{"Authorization": "{authorization}"}, Consumes: []string{"$[*].target", "$[*].maintenance.until", "$[*].maintenance.reason"},
			KeepsElements: []string{"$"}, // one is in maintenance, the others are not
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				got, err := nodescontrol.New(base, stateBearer(op.Params["authorization"])).Nodes(ctx)
				if err == nil && !slices.ContainsFunc(got, func(n nodescontrol.Node) bool { return n.Maintenance != nil }) {
					err = fmt.Errorf("the nodes read %+v, want one in maintenance", got)
				}
				return err
			}},
	)
}
