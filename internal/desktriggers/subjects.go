package desktriggers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// What a person is shown of a wait that closed: its label and what it was
// about (qits-5450). The desk's own message has the wait's turn instead.

const (
	// SourceWait is the source of the lines of the desk's own waits.
	SourceWait = "wait"
	// waitLabelMax is the longest a wait's own label is shown.
	waitLabelMax = 120
	// subjectWithin is how long finding a wait's subject may take: the desk's
	// turn waits for it.
	subjectWithin = 3 * time.Second
)

// Shown is what a person is shown of a wait's line. Ref is "" when the wait
// was about nothing that has a name, ProjectID "" when that is of no known
// project. A Ref with a word before the id is no link on the page.
type Shown struct{ Ref, ProjectID, Label string }

// waitSubject is what a DeskWaitClosed says that the wait was about. An event of
// a qits-workspaces before qits-5450 has none of it.
type waitSubject struct {
	Kind string `json:"subjectKind"`
	// Ref is as the wait's selection names it, in an older wait a UUID.
	Ref string `json:"subjectRef"`
	// QualifiedID is absent until qits-workspaces looked it up.
	QualifiedID string `json:"subjectQualifiedId"`
}

// shownSubject finds the subject. One that is not known, or cannot be read, is
// logged and shown by the name the event has.
func (w waitClosed) shownSubject(ctx context.Context, q *store.Queries, waitID string, s waitSubject) (ref, projectID string) {
	ctx, cancel := context.WithTimeout(ctx, subjectWithin)
	defer cancel()
	name := cmp.Or(strings.TrimSpace(s.QualifiedID), strings.TrimSpace(s.Ref))
	if name == "" {
		return "", ""
	}
	var err error
	switch s.Kind {
	case "WORK_ITEM", "COMMENTS":
		ref, projectID, err = shownItem(ctx, q, name)
	case "BRANCH":
		item := branchItem(name)
		if item == "" {
			return "branch " + name, ""
		}
		ref, projectID, err = shownItem(ctx, q, item)
	case "RELEASE_REQUEST":
		ref, projectID, err = w.shownRequest(ctx, q, name)
	case "CI_RUN":
		return "step run " + name, ""
	default:
		return "", ""
	}
	if err != nil {
		w.d.Log.Warn("what a wait of the desk was about could not be found; its line has no link", "wait", waitID,
			"kind", s.Kind, "subject", name, "error", err)
	}
	return ref, projectID
}

func shownItem(ctx context.Context, q *store.Queries, name string) (ref, projectID string, err error) {
	unlinked := "work item " + name
	e, err := resolve.Entity(ctx, q, name)
	if err != nil {
		return unlinked, "", err
	}
	item, err := resolve.Item(ctx, q, e)
	if err != nil {
		return unlinked, "", err
	}
	if item.QualifiedID == "" {
		return unlinked, "", errors.New("the work item has no qualified id")
	}
	return item.QualifiedID, e.ProjectID, nil
}

func (w waitClosed) shownRequest(ctx context.Context, q *store.Queries, name string) (ref, projectID string, err error) {
	unlinked := "release request " + name
	if !resolve.IsToken(name) {
		return unlinked, "", errors.New("this is no release request's name")
	}
	r, err := w.d.ReleasesOf().NeededRequest(ctx, name)
	if err != nil {
		return unlinked, "", err
	}
	if r == nil {
		return unlinked, "", app.ErrUnknown
	}
	unlinked = "release request " + r.QualifiedID
	p, err := project(ctx, q, r.ProjectSlug)
	if err != nil {
		return unlinked, "", err
	}
	if p == nil {
		return unlinked, "", fmt.Errorf("its project %q is not known", r.ProjectSlug)
	}
	return r.QualifiedID, p.ID, nil
}

// shownLabel is "<the wait's label>: matched", or how else it ended.
func shownLabel(label, state string) string {
	ended := oneLine(strings.ToLower(strings.ReplaceAll(state, "_", " ")), waitLabelMax)
	if ended == "" {
		ended = "closed"
	}
	if label = oneLine(label, waitLabelMax); label != "" {
		return label + ": " + ended
	}
	return "wait " + ended
}

// ShownWait is what a person is shown of the line of a wait. A line stored
// without it has the first line of its turn.
func ShownWait(e store.DeskTriggerEvent) Shown {
	if e.ShownLabel != nil {
		return Shown{Ref: text(e.ShownRef), ProjectID: text(e.ShownProjectID), Label: *e.ShownLabel}
	}
	first, _, _ := strings.Cut(strings.TrimSpace(text(e.Label)), "\n")
	return Shown{Label: oneLine(first, waitLabelMax)}
}
