package desk

import (
	"context"
	"sync"
)

// passes runs one pass at a time. While one runs, all further callers share the
// next: it has not begun, so it sees what each of them wrote. Unlike with
// turns, a caller waits until its pass is over.
type passes struct {
	mu      sync.Mutex // guards the others
	running bool
	next    *pass
}

type pass struct {
	run     func()
	callers int
	done    chan struct{}
}

// do has fn run and waits for it, or until ctx ends. fn runs on without the
// caller, since others may wait for it, so it must not depend on ctx;
// nor may it panic, which nobody would recover.
func (p *passes) do(ctx context.Context, fn func()) {
	p.mu.Lock()
	if p.next == nil {
		p.next = &pass{run: fn, done: make(chan struct{})}
	}
	mine := p.next
	mine.callers++
	if !p.running {
		p.running = true
		go p.work()
	}
	p.mu.Unlock()
	select {
	case <-mine.done:
	case <-ctx.Done():
	}
}

// work runs the passes until none waits.
func (p *passes) work() {
	for {
		p.mu.Lock()
		now := p.next
		p.next = nil
		p.running = now != nil
		p.mu.Unlock()
		if now == nil {
			return
		}
		p.one(now)
	}
}

// one runs a pass; its callers are answered however it ends.
func (p *passes) one(now *pass) {
	defer close(now.done)
	now.run()
}
