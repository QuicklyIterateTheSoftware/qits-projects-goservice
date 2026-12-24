package contracts_test

import (
	"context"
	"fmt"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	systemgoldenmasters "qits.wohlben.eu/qits-system-golden-masters"
)

// systemLeasesClient is the call site of the calls to qits-system.
const systemLeasesClient = "internal/systemleases.Client.get"

type bearer string

func (b bearer) Token(context.Context) (string, error) { return string(b), nil }

// systemLeasesPact is this service's one call to qits-system, from its golden
// masters: how many more workspace leases its targets can grant.
func systemLeasesPact(t *testing.T) contracts.ConsumerPact {
	system := contracts.MustReadGoldenMasters(t, systemgoldenmasters.FS, "qits-system-goservice")
	return system.Pact(t, "qits-projects-goservice", nil,
		contracts.GoldenRow{Trigger: contracts.OnOperation("dispatchWork"), State: "a connected target with leases",
			// The desk's press checks the targets' workspace capacity (qits-3455).
			OperationID: "getTargetCapacity", Client: systemLeasesClient,
			Consumes: []string{"grantable", "held", "queued", "$.targets[*].name", "$.targets[*].held",
				"$.targets[*].grantable", "$.targets[*].detail"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c, err := systemleases.New(base, bearer("qits_tok_contract-qits-projects")).Capacity(ctx, systemleases.WorkspaceSlot)
				if err == nil && (c.Grantable <= 0 || c.Held < 1 || len(c.Targets) != 1 || c.Targets[0].Name != "lab" || c.Targets[0].Grantable != c.Grantable) {
					err = fmt.Errorf("the capacity read %+v", c)
				}
				return err
			}},
	)
}
