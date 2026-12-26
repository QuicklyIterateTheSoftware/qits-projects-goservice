package desk

import (
	"context"
	"sync"
)

// passes runs one pass per project at a time. While one runs, all further
// callers share the next: it has not begun, so it sees what each of them
// wrote. Unlike with turns, a caller waits until its pass is over.
type passes struct {
	mu       sync.Mutex
	projects map[string]*queue
}

// queue is the passes of one project; passes.mu guards it.
type queue struct {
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
func (p *passes) do(ctx context.Context, project string, fn func()) {
	p.mu.Lock()
	q := p.projects[project]
	if q == nil {
		if p.projects == nil {
			p.projects = map[string]*queue{}
		}
		q = &queue{}
		p.projects[project] = q
	}
	if q.next == nil {
		q.next = &pass{run: fn, done: make(chan struct{})}
	}
	mine := q.next
	mine.callers++
	if !q.running {
		q.running = true
		go p.work(q)
	}
	p.mu.Unlock()
	select {
	case <-mine.done:
	case <-ctx.Done():
	}
}

// work runs the queue's passes until none waits.
func (p *passes) work(q *queue) {
	for {
		p.mu.Lock()
		now := q.next
		q.next = nil
		q.running = now != nil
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
