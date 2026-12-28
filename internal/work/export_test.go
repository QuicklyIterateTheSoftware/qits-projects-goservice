package work

import (
	"context"
	"sync/atomic"
	"time"
)

// Excerpts counts the excerpts list rows compute, for the tests of
// package work_test.
var Excerpts atomic.Int64

func init() { countExcerpt = func() { Excerpts.Add(1) } }

// SweepFor gives the sweeps of stale branches that time until the answer is called.
func SweepFor(d time.Duration) (restore func()) {
	before := sweepTime
	sweepTime = d
	return func() { sweepTime = before }
}

// SetNewFor sets how long the queue leaves a new item alone; the answer sets it back.
func SetNewFor(d time.Duration) func() {
	was := newFor
	newFor = d
	return func() { newFor = was }
}

// SetOthersWithin sets how long one question whether others work on an item may
// take; the answer sets it back.
func SetOthersWithin(d time.Duration) func() {
	was := othersWithin
	othersWithin = d
	return func() { othersWithin = was }
}

// SetSweepAtMove sets how long a move reads repositories; the answer sets it back.
func SetSweepAtMove(d time.Duration) func() {
	was := sweepAtMove
	sweepAtMove = d
	return func() { sweepAtMove = was }
}

// RunDueChecks runs the loop of KeepClosingVerified until nothing is due.
func (s Service) RunDueChecks(ctx context.Context) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	s.keepClosingVerified(ctx, stop)
}

// RunChecks runs the loop of KeepClosingVerified until ctx ends, and calls idle
// each time nothing runs and nothing is due.
func (s Service) RunChecks(ctx context.Context, idle func()) { s.keepClosingVerified(ctx, idle) }

// CloseAfter and HeldAgain are the times of the checks of VERIFIED tickets.
const CloseAfter, HeldAgain, HeldTries = closeAfter, heldAgain, heldTries
