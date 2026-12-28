package contracts_test

import (
	"context"
	"fmt"
	"net/http"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// capacityClient is the call site of the capacity read.
const capacityClient = "internal/systemleases.Client.get"

// capacityRow is the queue's capacity read (qits-3455), which qits-workspaces
// answers since qits-5341 in the shape of qits-system's WORKSPACE capacity:
// the sums, and each target's name, held, grantable and why it grants none,
// which the queue reads before it makes a worker.
func capacityRow() contracts.GoldenRow {
	return contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.PassQueue"), State: "workspace capacity on a placement node and lease targets",
		OperationID: "getWorkspaceCapacity", Client: capacityClient,
		Consumes: []string{"grantable", "held", "queued", "$.targets[*].name", "$.targets[*].held",
			"$.targets[*].grantable", "$.targets[*].detail"},
		Call: func(ctx context.Context, base string, op contracts.Operation) error {
			c, err := (&systemleases.Client{BaseURL: base, HTTP: http.DefaultClient}).Capacity(ctx, systemleases.WorkspaceSlot)
			if err == nil && (c.Grantable <= 0 || c.Held < 1 || len(c.Targets) == 0 || c.Targets[0].Name == "") {
				err = fmt.Errorf("the capacity read %+v", c)
			}
			return err
		}}
}
