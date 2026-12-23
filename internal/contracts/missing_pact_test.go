package contracts_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	githostgoldenmasters "qits.wohlben.eu/qits-githost-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/releases"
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
// branch got new ones (qits-5068). Not bound, for want of a recording:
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
			}})
}

// releasePact binds the code of qits-release's 404 that makes a release
// request unknown, and so drops the desk's lines about it (qits-4626), and the
// project's open requests that keep a ticket from DONE (qits-4802).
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
			}})
}
