package work_test

import (
	"context"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// The desk triggers' issues: filed, read and resolved as qits-projects with
// qits:system, through the work APIs' own rules (Java DeskTriggerIssues).
func TestTheServicesOwnIssues(t *testing.T) {
	f := setup(t)
	i := work.Issues{S: work.Service{D: f.env.Deps}}
	ctx := context.Background()
	q, err := i.OpenIssue(ctx, f.alpha, "Desk trigger never taken", "Typed at 10:00.")
	if err != nil || !strings.HasPrefix(q, "alpha-") {
		t.Fatal(q, err)
	}
	if open, err := i.IssueOpen(ctx, q); err != nil || !open {
		t.Fatal(open, err)
	}
	if err := i.ResolveIssue(ctx, q, "A later turn\n  landed."); err != nil {
		t.Fatal(err)
	}
	if open, err := i.IssueOpen(ctx, q); err != nil || open || f.status(q) != "RESOLVED" {
		t.Fatal(open, err)
	}
	item := f.must(200, "GET", "/work/"+q, f.admin, nil)
	if str(item, "createdBy") != work.IssuePrincipal {
		t.Fatal(item)
	}
	if _, err := i.IssueOpen(ctx, "alpha-999"); err == nil {
		t.Fatal("an unknown issue")
	}
	if err := i.ResolveIssue(ctx, "alpha-999", "x"); err == nil {
		t.Fatal("an unknown issue")
	}
	if _, err := i.OpenIssue(ctx, "nope", "t", "d"); err == nil {
		t.Fatal("an unknown project")
	}
}
