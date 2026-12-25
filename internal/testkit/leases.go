package testkit

import (
	"context"
	"fmt"
	"sync"

	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

// Leases is a fake qits-system that tells its capacity.
type Leases struct {
	mu sync.Mutex
	// Err, when set, is every call's answer.
	Err error
	// Room is the workspace capacity Capacity answers; nil answers an
	// error.
	Room *systemleases.Capacity
}

// Capacity answers Room, or an error when it is nil or Err is set.
func (l *Leases) Capacity(context.Context, string) (*systemleases.Capacity, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Err != nil {
		return nil, l.Err
	}
	if l.Room == nil {
		return nil, fmt.Errorf("no capacity")
	}
	c := *l.Room
	return &c, nil
}
