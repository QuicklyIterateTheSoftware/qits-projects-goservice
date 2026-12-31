package work

import (
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestBetterWarmTieBreaking(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	p := &queuePass{
		now: t0,
		quota: quotaState{
			held: map[string]quotaHold{
				"AGY": {until: t0.Add(30 * time.Minute), why: "short hold"},
			},
		},
	}

	unheldWorkingOldHigh := &queueWorker{
		Worker: workspaces.Worker{Name: "worker-1", State: workspaces.WorkerWorking, Harness: "CLAUDE", CreatedAt: t0},
		had:    5,
	}
	shortHeldWorkingNewLow := &queueWorker{
		Worker: workspaces.Worker{Name: "worker-9", State: workspaces.WorkerWorking, Harness: "AGY", CreatedAt: t0.Add(time.Hour)},
		had:    0,
	}
	if !p.betterWarm(unheldWorkingOldHigh, shortHeldWorkingNewLow) || p.betterWarm(shortHeldWorkingNewLow, unheldWorkingOldHigh) {
		t.Fatal("expected unheld harness to beat short-held harness regardless of state, had, or age")
	}

	unheldStartedNewLow := &queueWorker{
		Worker: workspaces.Worker{Name: "worker-8", State: workspaces.WorkerStarted, Harness: "CLAUDE", CreatedAt: t0.Add(time.Hour)},
		had:    0,
	}
	if !p.betterWarm(unheldWorkingOldHigh, unheldStartedNewLow) || p.betterWarm(unheldStartedNewLow, unheldWorkingOldHigh) {
		t.Fatal("expected WORKING to beat STARTED regardless of had or age")
	}

	unheldWorkingOldLow := &queueWorker{
		Worker: workspaces.Worker{Name: "worker-2", State: workspaces.WorkerWorking, Harness: "CLAUDE", CreatedAt: t0},
		had:    1,
	}
	unheldWorkingNewHigh := &queueWorker{
		Worker: workspaces.Worker{Name: "worker-7", State: workspaces.WorkerWorking, Harness: "CLAUDE", CreatedAt: t0.Add(time.Hour)},
		had:    2,
	}
	if !p.betterWarm(unheldWorkingOldLow, unheldWorkingNewHigh) || p.betterWarm(unheldWorkingNewHigh, unheldWorkingOldLow) {
		t.Fatal("expected lowest had to beat higher had regardless of age")
	}

	unheldWorkingNewerSameHad := &queueWorker{
		Worker: workspaces.Worker{Name: "worker-1", State: workspaces.WorkerWorking, Harness: "CLAUDE", CreatedAt: t0.Add(time.Minute)},
		had:    1,
	}
	if !p.betterWarm(unheldWorkingNewerSameHad, unheldWorkingOldLow) || p.betterWarm(unheldWorkingOldLow, unheldWorkingNewerSameHad) {
		t.Fatal("expected newer CreatedAt to beat older on equal had")
	}

	sameTimeHigherName := &queueWorker{
		Worker: workspaces.Worker{Name: "worker-3", State: workspaces.WorkerWorking, Harness: "CLAUDE", CreatedAt: t0},
		had:    1,
	}
	if !p.betterWarm(sameTimeHigherName, unheldWorkingOldLow) || p.betterWarm(unheldWorkingOldLow, sameTimeHigherName) {
		t.Fatal("expected higher Name to beat lower Name on equal CreatedAt and had")
	}
}
