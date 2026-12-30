package desktriggers

import (
	"context"
	"fmt"
	"strings"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// workerMemoryRequestedEvent is the wire name qits-workspaces publishes under
// when a live worker asks the desk for more memory for one open item (qits-5869).
const workerMemoryRequestedEvent = "WorkerMemoryRequested"

// workerMemoryRequested wakes the platform's delivery desk immediately with the
// live memory snapshot so the desk can grant or refuse with one command.
type workerMemoryRequested struct{ news }

func (workerMemoryRequested) ID() string      { return "worker-memory-requested" }
func (workerMemoryRequested) Order() int      { return 35 }
func (workerMemoryRequested) Names() []string { return []string{workerMemoryRequestedEvent} }

type workerMemoryRequestedPayload struct {
	RequestID        string  `json:"requestId"`
	AgentID          string  `json:"agentId"`
	WorkerName       string  `json:"workerName"`
	ItemQualifiedID  string  `json:"itemQualifiedId"`
	ItemEntityID     string  `json:"itemEntityId"`
	AskedMb          int32   `json:"askedMb"`
	RequestedMb      int32   `json:"requestedMb"`
	InitialMemoryMb  int32   `json:"initialMemoryMb"`
	CappedToInitial  bool    `json:"cappedToInitial"`
	Reason           string  `json:"reason"`
	CurrentMemoryMb  *int32  `json:"currentMemoryMb"`
	UsedMemoryMb     *int32  `json:"usedMemoryMb"`
	Node             *string `json:"node"`
	NodeFreeMemoryMb *int32  `json:"nodeFreeMemoryMb"`
}

func (workerMemoryRequested) Qualify(_ context.Context, _ *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	var e workerMemoryRequestedPayload
	if err := f.Decode(&e); err != nil {
		return nil, err
	}
	reqID, err := ids.Parse(e.RequestID)
	if err != nil {
		return nil, fmt.Errorf("a worker memory request without a UUID: %w", err)
	}
	if e.RequestedMb <= 0 {
		return nil, fmt.Errorf("worker memory request %s has non-positive requestedMb %d", reqID, e.RequestedMb)
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	worker := plain(e.WorkerName, nodeNameMax)
	if worker == "" {
		worker = "a worker"
	}
	item := plain(e.ItemQualifiedID, nodeNameMax)
	if item == "" {
		item = plain(e.ItemEntityID, nodeNameMax)
	}
	if item == "" {
		item = "an item"
	}
	return []Trigger{{
		ProjectID:  caller.PlatformProject,
		ItemRef:    "memory-request " + reqID.String(),
		ItemID:     reqID.String(),
		Cause:      worker,
		Label:      workerMemoryLabel(worker, item, e),
		EventID:    id,
		OccurredAt: f.OccurredAt,
	}}, nil
}

func workerMemoryLabel(worker, item string, e workerMemoryRequestedPayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s asks for %s for %s", worker, formatMemoryMb(e.RequestedMb), item)
	if e.CappedToInitial {
		fmt.Fprintf(&b, " (cut from %s to initial %s)", formatMemoryMb(e.AskedMb), formatMemoryMb(e.InitialMemoryMb))
	}
	var metrics []string
	if e.CurrentMemoryMb != nil {
		metrics = append(metrics, "current "+formatMemoryMb(*e.CurrentMemoryMb))
	}
	if e.UsedMemoryMb != nil {
		metrics = append(metrics, "used (non-cache) "+formatMemoryMb(*e.UsedMemoryMb))
	}
	if e.InitialMemoryMb > 0 {
		metrics = append(metrics, "initial "+formatMemoryMb(e.InitialMemoryMb))
	}
	if e.Node != nil && !blank(*e.Node) {
		if e.NodeFreeMemoryMb != nil {
			metrics = append(metrics, fmt.Sprintf("node %s (%s free)", nodeName(*e.Node), formatMemoryMb(*e.NodeFreeMemoryMb)))
		} else {
			metrics = append(metrics, "node "+nodeName(*e.Node))
		}
	} else if e.NodeFreeMemoryMb != nil {
		metrics = append(metrics, "node free "+formatMemoryMb(*e.NodeFreeMemoryMb))
	}
	if len(metrics) > 0 {
		b.WriteString("; ")
		b.WriteString(strings.Join(metrics, ", "))
	}
	if reason := plain(e.Reason, detailMax); reason != "" {
		b.WriteString("; reason (as data): ")
		b.WriteString(reason)
	}
	return b.String()
}

func formatMemoryMb(mb int32) string {
	if mb >= 1024 && mb%1024 == 0 {
		return fmt.Sprintf("%d GB (%d MiB)", mb/1024, mb)
	}
	return fmt.Sprintf("%d MiB", mb)
}

func (workerMemoryRequested) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		reqID := strings.TrimPrefix(e.ItemRef, "memory-request ")
		return "Worker memory request " + reqID + ": answer with `qits workers memory grant --id " + reqID +
			"` (optional `--gb <N>`) or `qits workers memory refuse --id " + reqID + ` --reason "..."` + "`. " + text(e.Label)
	})
}
