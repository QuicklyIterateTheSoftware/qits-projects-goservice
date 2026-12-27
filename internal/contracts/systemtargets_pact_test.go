package contracts_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemtargets"
	systemgoldenmasters "qits.wohlben.eu/qits-system-golden-masters"
)

// systemTargetsPact is the read of qits-system's targets: which is in
// maintenance, for the desk's opening message (qits-5515): the sweep sends it
// and getDeskOpening answers it. Not bound, as no
// recording has one: the end of a maintenance.
func systemTargetsPact(t *testing.T) contracts.ConsumerPact {
	return contracts.MustReadGoldenMasters(t, systemgoldenmasters.FS, "qits-system-goservice").Pact(t, "qits-projects-goservice", nil,
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "a target with a maintenance schedule",
			OperationID: "listTargets", Client: "internal/systemtargets.Client.Targets",
			Consumes: []string{"$[*].name", "$[*].maintenance.active", "$[*].maintenance.reason", "$[*].maintenance.startedBy"},
			Call: func(ctx context.Context, base string, _ contracts.Operation) error {
				got, err := (&systemtargets.Client{BaseURL: base, HTTP: http.DefaultClient}).Targets(ctx)
				if err == nil && (len(got) != 1 || !got[0].Maintenance.Active || got[0].Maintenance.Reason == "" || got[0].Maintenance.StartedBy == "") {
					err = fmt.Errorf("the targets read %+v", got)
				}
				return err
			}})
}
