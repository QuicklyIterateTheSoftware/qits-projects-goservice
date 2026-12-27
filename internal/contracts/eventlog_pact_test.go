package contracts_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	eventsgoldenmasters "qits.wohlben.eu/qits-events-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/contracts"

	"qits.wohlben.eu/qits-projects-goservice/internal/eventlog"
)

// eventLogPact is the queue's read of a worker's last use of tokens (qits-5552).
// qits-events records no such read of an AgentUsageRecorded, so it is bound by
// one of another event with the same query but for its since. Not by one with two
// attrs that hold params: a pact keeps one of them, at random.
func eventLogPact(t *testing.T) contracts.ConsumerPact {
	return contracts.MustReadGoldenMasters(t, eventsgoldenmasters.FS, "qits-events-service").Pact(t, "qits-projects-goservice", nil,
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.KeepQueue"), State: "a project with recent events, filtered by name",
			OperationID: "listEvents", Client: "internal/eventlog.Client.Last", Consumes: []string{"events[].occurredAt"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				at, err := (&eventlog.Client{BaseURL: base, HTTP: http.DefaultClient}).Last(ctx, "ReleaseRequestStateChanged", time.Time{}, "projectid="+op.Params["projectId"])
				if err == nil && (at == nil || at.IsZero()) {
					err = errors.New("no event was read")
				}
				return err
			}})
}
