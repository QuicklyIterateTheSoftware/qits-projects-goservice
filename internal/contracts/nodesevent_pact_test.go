package contracts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
)

// nodesEventPact is what the desk reads of NodeDirectConnectionSuggested, from
// the payload the nodes control service recorded, through the desk trigger
// source that reads it (qits-4986).
func nodesEventPact(t *testing.T) contracts.ConsumerPact {
	const name = desktriggers.NameNodeDirectConnectionSuggested
	return nodesControl(t).EventPact(t, "qits-projects-goservice", contracts.GoldenEvent{
		Event: name, State: "two nodes at one place, asked by the agent of one", OperationID: "putAgentReport",
		Listener: desktriggers.ConsumerID,
		Consumes: []string{"suggestionId", "callerName", "calleeName", "address", "port", "roundTripMicros"},
		Handle: func(ctx context.Context, payload []byte) error {
			var sent struct {
				SuggestionID, CallerName, CalleeName, Address string
				Port                                          int
			}
			if err := json.Unmarshal(payload, &sent); err != nil {
				return err
			}
			for _, src := range desktriggers.New(&app.Deps{}).Sources {
				if src.ID() != "connection-suggested" {
					continue
				}
				got, err := src.Qualify(ctx, nil, name, eventstream.Frame{ID: ids.New().String(), Name: name, Payload: string(payload)})
				if err != nil {
					return err
				}
				want := fmt.Sprintf("%s can call %s directly (%s:%d, ", sent.CallerName, sent.CalleeName, sent.Address, sent.Port)
				if len(got) != 1 || got[0].ItemID != sent.SuggestionID || !strings.HasPrefix(got[0].Label, want) {
					return fmt.Errorf("the event reads %+v", got)
				}
				return nil
			}
			return fmt.Errorf("no source reads %s", name)
		},
	})
}
