package work

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

// IssuePrincipal is who files and resolves the desk triggers' issues: the
// name the audit and the thread show (Java DeskTriggerIssues.PRINCIPAL).
const IssuePrincipal = "qits-projects"

// Issues files and resolves issues as this service, through the same rules
// as the work APIs (Java DeskTriggerIssues): a platform service with
// qits:system.
type Issues struct{ S Service }

func (i Issues) self() caller.Caller { return caller.Self(IssuePrincipal) }

// OpenIssue files an OPEN issue in the project and answers its qualified
// id.
func (i Issues) OpenIssue(ctx context.Context, projectID, title, description string) (string, error) {
	raw, err := json.Marshal(map[string]string{"archetype": apigen.ArchetypeIssue.String(), "project": projectID, "title": title,
		"description": description})
	if err != nil {
		return "", err
	}
	body, err := ojson.Members(raw)
	if err != nil {
		return "", err
	}
	item, err := i.S.create(ctx, i.self(), body)
	if err != nil {
		return "", err
	}
	return deref(item.QualifiedID), nil
}

// IssueOpen is true while the issue is OPEN.
func (i Issues) IssueOpen(ctx context.Context, qualifiedID string) (bool, error) {
	e, err := i.S.resolve(ctx, qualifiedID)
	if err != nil {
		return false, err
	}
	return e.Status == lifecycle.Open, nil
}

var breaks = regexp.MustCompile(`\s*(?:\r\n|[\n\x0B\f\r\x{0085}\x{2028}\x{2029}])\s*`)

// ResolveIssue moves the issue to RESOLVED with reason on one line.
func (i Issues) ResolveIssue(ctx context.Context, qualifiedID, reason string) error {
	e, err := i.S.resolve(ctx, qualifiedID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]string{"target": lifecycle.Resolved,
		"reason": strings.TrimSpace(breaks.ReplaceAllString(reason, " "))})
	if err != nil {
		return err
	}
	_, err = i.S.setStatus(ctx, i.self(), e, raw)
	return err
}
