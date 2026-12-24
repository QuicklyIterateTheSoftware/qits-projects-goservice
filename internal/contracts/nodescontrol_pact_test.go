package contracts_test

import (
	"context"
	"fmt"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	nodescontrolgm "qits.wohlben.eu/qits-projects-goservice/internal/contracts/foreign/nodescontrol"
	"qits.wohlben.eu/qits-projects-goservice/internal/nodescontrol"
)

// nodesControl are the golden masters of the nodes control service.
func nodesControl(t *testing.T) *contracts.GoldenMasters {
	return contracts.MustReadGoldenMasters(t, nodescontrolgm.FS, "nodes-control-goservice")
}

// nodesControlPact is this service's one call to the nodes control service,
// from its golden masters: whether a suggested direct connection is still open
// before the desk is told of it (qits-4986). A list's values are bound by type
// only (the library's Exact takes no array), so the words of the state are not.
func nodesControlPact(t *testing.T) contracts.ConsumerPact {
	row := func(state, want string, consumes ...string) contracts.GoldenRow {
		return contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: state,
			OperationID: "listSuggestions", Client: "internal/nodescontrol.Client.SuggestionStates",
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
	)
}
