package contracts_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
	workspacesgoldenmasters "qits.wohlben.eu/qits-workspaces-golden-masters"
)

// workspacesClient is the call site of the calls to qits-workspaces.
const workspacesClient = "internal/workspaces.Client.do"

// workspacesPact binds the fields that say whether an agent is ad-hoc, on which
// the permission to schedule hangs (qits-4863). qits-workspaces records no ad-hoc
// agent for getAgent, only a standing one: the pact binds where the kind stands,
// and that another kind schedules nothing.
func workspacesPact(t *testing.T) contracts.ConsumerPact {
	gm := contracts.MustReadGoldenMasters(t, workspacesgoldenmasters.FS, "qits-workspaces-goservice")
	return gm.Pact(t, "qits-projects-goservice", nil,
		contracts.GoldenRow{Trigger: contracts.OnOperation("setWorkStatus"), State: "a running standing agent",
			OperationID: "getAgent", Client: workspacesClient,
			Consumes: []string{"agentId", "state", "kind", "name", "projectId"}, Exact: []string{"state", "kind"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				a, err := c.AdhocAgent(ctx, op.Params["agentId"])
				if err == nil && a != nil {
					err = fmt.Errorf("a standing agent reads as the ad-hoc agent %+v", *a)
				}
				return err
			}})
}
