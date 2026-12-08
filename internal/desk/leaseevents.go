package desk

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// LeaseConsumerID is the durable consumer of qits-system's lease events.
const LeaseConsumerID = "projects-goservice-desk-leases"

// leaseChanged is qits-system's TargetLeaseChanged, the parts a desk reads.
type leaseChanged struct {
	LeaseID  string `json:"leaseId"`
	OwnerRef string `json:"ownerRef"`
	SlotType string `json:"slotType"`
	TargetID string `json:"targetId"`
	State    string `json:"state"`
	Detail   string `json:"detail"`
}

// LeaseListener applies qits-system's TargetLeaseChanged of a DESK lease
// to the desk that holds it, as it happens (Java TargetLeaseEvents, its
// event half). The keeper's listing is the catch-up; a lease no desk holds
// changes nothing. desks answers the service, nil until it is attached:
// an event before then is left to the listing. Only when the desks are
// owned.
func LeaseListener(desks func() *Service) eventstream.Listener {
	return eventstream.Listener{ConsumerID: LeaseConsumerID, Names: []string{"TargetLeaseChanged"},
		Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
			s := desks()
			if s == nil || s.Leases == nil {
				return nil
			}
			var e leaseChanged
			if err := json.Unmarshal([]byte(f.Payload), &e); err != nil || e.SlotType != systemleases.SlotType {
				return nil
			}
			id, err := ids.Parse(strings.TrimSpace(e.LeaseID))
			if err != nil {
				return nil
			}
			l := systemleases.Lease{ID: id.String(), OwnerRef: e.OwnerRef, SlotType: e.SlotType,
				State: systemleases.State(e.State), Detail: e.Detail}
			if t, err := ids.Parse(strings.TrimSpace(e.TargetID)); err == nil {
				l.TargetID = t.String()
			}
			s.observe(ctx, l)
			return nil
		}}
}
