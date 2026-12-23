package contracts_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	githostgoldenmasters "qits.wohlben.eu/qits-githost-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/releases"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
	releasegoldenmasters "qits.wohlben.eu/qits-release-golden-masters"
)

// The call sites of the calls to the githost and to qits-release.
const (
	githostClient = "internal/githost.Client.do"
	releaseClient = "internal/releases.Client.do"
)

// githostPact binds the codes of the githost's 404s that make a project.yml
// missing, and so reset the project's configuration to the defaults
// (qits-4626), and the commit of each branch, which tells whether a released
// branch got new ones (qits-5068), and the repository rows with their ids
// (qits-4870). Not bound, for want of a recording:
// no-such-repository of a repository row and of a branch list, no-such-project
// of a project's removal. Nor is a branch's ahead: it is null for main, and the
// kit cannot express that.
func githostPact(t *testing.T) contracts.ConsumerPact {
	gm := contracts.MustReadGoldenMasters(t, githostgoldenmasters.FS, "qits-githost-goservice")
	missing := func(state, rev string) contracts.GoldenRow {
		return contracts.GoldenRow{Trigger: contracts.OnOperation("reconcileProject"), State: state,
			OperationID: "getRepositoryFile", Variant: state, Client: githostClient,
			Consumes: []string{"error"}, Exact: []string{"error"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &githost.Client{BaseURL: base, HTTP: http.DefaultClient}
				if _, err := c.File(ctx, op.Params["repositoryId"], op.Params[rev], op.Params["path"]); !errors.Is(err, githost.ErrNotFound) {
					return fmt.Errorf("the file does not read as missing: %v", err)
				}
				return nil
			}}
	}
	// The row of a repository the githost made: this service answers it.
	madeRow := []string{"id", "name", "projectId", "mainBranch", "archetype", "cloneUrl"}
	made := func(r githost.RepositoryRecord, err error) error {
		if err == nil && (r.ID == "" || r.ProjectID == "" || r.Name == nil) {
			err = fmt.Errorf("the new repository reads %+v", r)
		}
		return err
	}
	return gm.Pact(t, "qits-projects-goservice", nil,
		missing("a repository missing the requested path", "rev"),
		missing("a repository missing the requested commit", "sha"),
		missing("no repository with the given id", "rev"),
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a repository with a branch off main",
			OperationID: "listRepositoryBranches", Client: githostClient,
			Consumes: []string{"branches[].name", "branches[].sha"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &githost.Client{BaseURL: base, HTTP: http.DefaultClient}
				branches, err := c.ListBranches(ctx, op.Params["repositoryId"])
				if err == nil && (len(branches) != 2 || branches[0].Sha == "" || branches[1].Sha == "") {
					err = fmt.Errorf("the branches read %+v", branches)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a project with repository rows",
			OperationID: "getRepositoryRecord", Client: githostClient,
			Consumes: []string{"repository.id", "repository.projectId", "repository.name"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &githost.Client{BaseURL: base, HTTP: http.DefaultClient}
				r, err := c.Repository(ctx, op.Params["repositoryId"])
				if err == nil && (r.ID != op.Params["repositoryId"] || r.ProjectID != op.Params["projectId"] || r.Name == nil) {
					err = fmt.Errorf("the repository reads %+v", r)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("reconcileProject"), State: "a project with a wrapper repository",
			OperationID: "listProjectRepositoryRecords", Client: githostClient,
			Consumes: []string{"repositories[].id", "repositories[].name"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &githost.Client{BaseURL: base, HTTP: http.DefaultClient}
				rows, err := c.ProjectRepositories(ctx, op.Params["projectId"])
				if err == nil && (len(rows) == 0 || rows[0].ID == "" || rows[0].Name == nil) {
					err = fmt.Errorf("the repositories read %+v", rows)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("createProject"), State: "a new project",
			OperationID: "createProjectWrapperRepository", Client: githostClient, Consumes: madeRow,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &githost.Client{BaseURL: base, HTTP: http.DefaultClient}
				r, err := c.CreateWrapper(ctx, op.Params["projectId"], op.Params["projectSlug"], "")
				return made(r, err)
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("ensureAgentConfigRepository"), State: "a project with a wrapper repository",
			OperationID: "ensureAgentConfigRepository", Client: githostClient, Consumes: madeRow,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &githost.Client{BaseURL: base, HTTP: http.DefaultClient}
				r, _, err := c.EnsureAgentConfig(ctx, op.Params["projectId"])
				return made(r, err)
			}})
}

// releasePact binds the code of qits-release's 404 that makes a release
// request unknown, and so drops the desk's lines about it (qits-4626), the
// project's open requests that keep a ticket from DONE (qits-4802), and the ids
// of the branch deliveries and the requests (qits-4870).
//
// The client also names the project of the branch deliveries it asks for. The
// kit cannot send a state's param the recording does not, so the row asks without
// one. Not bound, as the recordings hold none: a request's detail,
// approvalState and approvalRequirements, and a delivery's version.
func releasePact(t *testing.T) contracts.ConsumerPact {
	gm := contracts.MustReadGoldenMasters(t, releasegoldenmasters.FS, "qits-release-service")
	return gm.Pact(t, "qits-projects-goservice", nil,
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "no release request with the given id",
			OperationID: "getProjectReleaseRequest", Client: releaseClient, Consumes: []string{"code"}, Exact: []string{"code"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				r, err := c.RequestState(ctx, op.Params["projectId"], op.Params["requestId"])
				if err == nil && r != nil {
					err = fmt.Errorf("the request reads %+v", r)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a project with steps running, next and waiting",
			OperationID: "listProjectReleaseRequests", Client: releaseClient,
			Consumes:  []string{"requests[].qualifiedId", "requests[].state", "requests[].sources[].name"},
			AnyLength: []string{"requests", "requests[].sources"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				// The pact's one source is main: its name stands for the item's branch.
				qid, _, err := c.OpenOfItem(ctx, op.Params["projectId"], "main")
				if err == nil && qid == "" {
					err = errors.New("the open request reads as none")
				}
				return err
			}},
		// The repository joins a delivery with the item's; its request says that
		// the branch is on its way.
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a folded release request with two branches",
			OperationID: "getBranchDeliveries", Client: releaseClient,
			Consumes: []string{"deliveries[].repoId", "deliveries[].repository", "deliveries[].step", "deliveries[].requestId",
				"deliveries[].qualifiedId"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ReleaseVerified(ctx, app.VerifiedItem{WrapperRepositoryID: op.Params["repoId"], WrapperBranch: op.Params["branch"]})
				if err == nil && (got.Failed || got.NothingToRelease || !strings.Contains(got.Sentence, op.Params["qualifiedId"])) {
					err = fmt.Errorf("the delivery reads %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "a folded release request with two branches",
			OperationID: "getProjectReleaseRequest", Client: releaseClient, Variant: "a folded request",
			Consumes: []string{"request.qualifiedId", "request.state", "request.mergedSha"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				r, err := c.RequestState(ctx, op.Params["projectId"], op.Params["qualifiedId"])
				if err == nil && (r == nil || r.QualifiedID == "" || r.State == "" || r.MergedSha == "") {
					err = fmt.Errorf("the request reads %+v", r)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("setWorkStatus"), State: "a folded release request with two branches",
			OperationID: "listRepositoryReleaseRequests", Client: releaseClient,
			Consumes:  []string{"requests[].qualifiedId", "requests[].state", "requests[].sources[].name"},
			AnyLength: []string{"requests", "requests[].sources"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: http.DefaultClient}
				qid, err := c.OpenCarrying(ctx, op.Params["repoId"], "main") // the pact's one source, as above
				if err == nil && qid == "" {
					err = errors.New("the open request reads as none")
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("setWorkStatus"), State: "a repository with a branch to release",
			OperationID: "createReleaseRequest", Client: releaseClient, Consumes: []string{"request.qualifiedId"},
			Body: []byte(`{"branch":"` + askedBranch + `","priority":"MEDIUM"}`), BodyType: "application/json",
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &releases.Client{BaseURL: base, HTTP: &http.Client{Transport: nothingYet{}}}
				got, err := c.ReleaseVerified(ctx, app.VerifiedItem{Branches: []workspaces.Branch{{RepositoryID: op.Params["repoId"], Branch: askedBranch}}})
				if err == nil && (got.Failed || !strings.HasPrefix(got.Sentence, "Asked qits-release")) {
					err = fmt.Errorf("the ask reads %+v", got)
				}
				return err
			}})
}

// askedBranch is the branch the pact asks a release for.
const askedBranch = "ticket/qits-12"

// nothingYet answers the reads before an ask, that nothing carries the branch
// yet, and sends the ask itself.
type nothingYet struct{}

func (nothingYet) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet {
		return http.DefaultTransport.RoundTrip(r)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"deliveries":[],"requests":[]}`))}, nil
}
