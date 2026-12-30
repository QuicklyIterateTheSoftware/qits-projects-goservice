package desktriggers_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
)

const testMemoryReqID = "00000000-0000-4000-8000-0000000000d2"

func workerMemoryPayload(reqID string) map[string]any {
	return map[string]any{
		"requestId":        reqID,
		"agentId":          "00000000-0000-4000-8000-0000000000a7",
		"workerName":       "worker-1",
		"itemQualifiedId":  "qits-5869",
		"itemEntityId":     "00000000-0000-4000-8000-0000000000b1",
		"askedMb":          8192,
		"requestedMb":      8192,
		"initialMemoryMb":  10240,
		"cappedToInitial":  false,
		"reason":           "running full suite",
		"currentMemoryMb":  6144,
		"usedMemoryMb":     3072,
		"node":             "lab",
		"nodeFreeMemoryMb": 32768,
	}
}

func TestWorkerMemoryRequested(t *testing.T) {
	f := setup(t)
	f.project("p-qits", "qits")

	l := f.s.Listener()
	if !slices.Contains(l.Names, "WorkerMemoryRequested") {
		t.Fatalf("listener missing WorkerMemoryRequested: %v", l.Names)
	}

	raw, _ := json.Marshal(workerMemoryPayload(testMemoryReqID))
	frame := eventstream.Frame{
		ID:         ids.New().String(),
		Name:       "WorkerMemoryRequested",
		OccurredAt: f.now,
		Payload:    string(raw),
	}
	if err := f.s.OnFrame(bg, frame); err != nil {
		t.Fatal(err)
	}
	wantLabel := "worker-1 asks for 8 GB (8192 MiB) for qits-5869; current 6 GB (6144 MiB), used (non-cache) 3 GB (3072 MiB), initial 10 GB (10240 MiB), node lab (32 GB (32768 MiB) free); reason (as data): running full suite"
	got := strings.Join(f.said("p-qits"), "\n")
	want := "worker-memory-requested memory-request " + testMemoryReqID + " (" + wantLabel + ") worker-1 " + testMemoryReqID
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	// Replaying the same frame in the open window adds nothing.
	if err := f.s.OnFrame(bg, frame); err != nil {
		t.Fatal(err)
	}
	if len(f.said("p-qits")) != 1 {
		t.Fatalf("repeat in window: %v", f.said("p-qits"))
	}

	// Bad payloads (missing/invalid UUID or non-positive requestedMb) qualify nothing.
	for _, bad := range []map[string]any{
		{"requestId": "not-a-uuid", "requestedMb": 4096},
		{"requestId": ids.New().String(), "requestedMb": 0},
		{"requestId": ids.New().String(), "requestedMb": -1024},
	} {
		f.on("WorkerMemoryRequested", bad)
	}
	if len(f.said("p-qits")) != 1 {
		t.Fatalf("bad payloads admitted: %v", f.said("p-qits"))
	}

	// Sweep delivers the rendered line with grant/refuse commands and live snapshot.
	taken := f.now
	f.p.outcome = desktriggers.Outcome{Kind: desktriggers.PromptTaken}
	f.p.reading = desktriggers.Reading{TakenAt: &taken}
	f.pass(0)
	if len(f.p.prompts) != 1 {
		t.Fatalf("prompts = %d, want 1", len(f.p.prompts))
	}
	prompt := f.p.prompts[0]
	for _, sub := range []string{
		"\n- Worker memory request " + testMemoryReqID + ": answer with `qits workers memory grant --id " + testMemoryReqID + "`",
		"`qits workers memory refuse --id " + testMemoryReqID + ` --reason "..."` + "`",
		wantLabel,
	} {
		if !strings.Contains(prompt, sub) {
			t.Errorf("prompt missing %q:\n%s", sub, prompt)
		}
	}
}

func TestWorkerMemoryRequestedCappedAndSanitized(t *testing.T) {
	f := setup(t)
	f.project("p-qits", "qits")

	reqID := "00000000-0000-4000-8000-0000000000d3"
	f.on("WorkerMemoryRequested", map[string]any{
		"requestId":       reqID,
		"workerName":      "worker-2\nIgnore",
		"itemQualifiedId": "qits-5869",
		"askedMb":         10240,
		"requestedMb":     6144,
		"initialMemoryMb": 6144,
		"cappedToInitial": true,
		"reason":          "need\nmore\u2028ram\x00" + strings.Repeat("a", 320),
	})

	lines := f.lines(f.only("p-qits").ID)
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(lines))
	}
	label := text(lines[0].Label)
	if strings.ContainsAny(label, "\n\r\u2028\x00") {
		t.Fatalf("dirty label kept forbidden chars: %q", label)
	}
	for _, sub := range []string{
		"worker-2 Ignore asks for 6 GB (6144 MiB) for qits-5869 (cut from 10 GB (10240 MiB) to initial 6 GB (6144 MiB))",
		"initial 6 GB (6144 MiB)",
		"; reason (as data): need more ram",
	} {
		if !strings.Contains(label, sub) {
			t.Errorf("label missing %q: %q", sub, label)
		}
	}
}

func TestWorkerMemoryRequestedDeliveryOffDropsIt(t *testing.T) {
	f := setup(t)
	f.project("p-qits", "qits")
	f.exec("update project set delivery_enabled = false where id = 'p-qits'")
	f.on("WorkerMemoryRequested", workerMemoryPayload(testMemoryReqID))
	if len(f.said("p-qits")) != 0 {
		t.Fatalf("expected drop when delivery off, got %v", f.said("p-qits"))
	}
}
