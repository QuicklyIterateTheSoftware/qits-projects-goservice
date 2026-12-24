package work

import "sync/atomic"

// Excerpts counts the excerpts list rows compute, for the tests of
// package work_test.
var Excerpts atomic.Int64

func init() { countExcerpt = func() { Excerpts.Add(1) } }
