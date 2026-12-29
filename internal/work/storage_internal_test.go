package work

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-integrations-golib/pgtest"

	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// A database that does not answer fails every work read and write with its
// error, never with an empty or a partial answer, and the helpers that only
// tell (a name, the items that need one) answer nothing rather than a guess.
func TestWorkWithoutADatabase(t *testing.T) {
	cfg, err := pgxpool.ParseConfig(pgtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := Service{D: &app.Deps{DB: pool, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	q := s.q()
	e := store.Entity{ID: "e", ProjectID: "p", Archetype: apigen.ArchetypeTicket.String(), Number: 1}
	r := &row{Entity: e}
	admin := caller.Self("dev")
	for name, err := range map[string]error{
		"get": func() error { _, err := s.get(gone, e); return err }(),
		"children": func() error {
			_, err := s.children(gone, store.Entity{ID: "e", Archetype: apigen.ArchetypeEpic.String()})
			return err
		}(),
		"list":         func() error { p := "p"; _, _, err := s.list(gone, &p, listQuery{}); return err }(),
		"list of some": func() error { p := "p"; _, _, err := s.list(gone, &p, listQuery{archetype: &r.Archetype}); return err }(),
		"list of all":  func() error { _, _, err := s.list(gone, nil, listQuery{archetype: &r.Archetype}); return err }(),
		"briefs":       func() error { _, err := s.briefs(gone, "p", []string{"e"}); return err }(),
		"treeOrder":    func() error { _, err := s.treeOrder(gone, []string{"p"}); return err }(),
		"treeKeys":     func() error { _, err := s.treeKeys(gone, []string{"p"}, true); return err }(),
		"whole":        func() error { _, err := s.whole(gone, []*row{r}); return err }(),
		"descendants":  func() error { _, err := descendants(gone, q, "e"); return err }(),
		"holding": func() error {
			_, err := s.holding(gone, &row{Entity: store.Entity{ID: "e", Status: lifecycle.Refined}})
			return err
		}(),
		"wrapper":      func() error { _, _, err := s.repositoriesOf("p").wrapper(gone); return err }(),
		"lookup":       func() error { _, err := lookup(gone, q, apigen.ArchetypeTicket.String(), "e"); return err }(),
		"loadTree":     func() error { _, err := loadTree(gone, q, "e"); return err }(),
		"requirePiece": s.requirePiece(gone, q, r, lifecycle.Refined),
		"auditRoot":    func() error { _, err := auditRoot(gone, q, "e"); return err }(),
		"move": func() error {
			_, err := s.move(gone, apigen.ArchetypeTicket.String(), "e", "", lifecycle.Refined, mover{}, dropOutcome{})
			return err
		}(),
		"replaceNeeds":  func() error { _, err := s.replaceNeeds(gone, access.Right{}, r, nil, nil); return err }(),
		"cycle":         func() error { _, err := s.cycle(gone, "e", []string{"x"}); return err }(),
		"needRefusals":  func() error { _, err := s.needRefusals(gone, "e", []stated{{id: ptr("x")}}); return err }(),
		"statedNeeds":   func() error { _, err := s.statedNeeds(gone, "p", "e", []needEntry{{item: ptr("x")}}); return err }(),
		"auditOf":       func() error { _, err := s.auditOf(gone, "e"); return err }(),
		"threadComment": func() error { _, err := s.threadComment(gone, e, "c"); return err }(),
		"comments":      func() error { _, err := s.comments(gone, admin, e); return err }(),
		"reportWaiting": s.reportWaiting(gone, "e", true, waitingFrame{Waiting: json.RawMessage("true")}),
		"closings":      func() error { _, err := s.wrapperClosings(gone, "p"); return err }(),
		"projectNeeds":  func() error { _, err := projectNeeds(gone, q, []string{"p"}); return err }(),
		"markImplement": func() error {
			_, err := s.markImplementing(gone, &row{Entity: e, Parent: ptr("f")}, &e, time.Now(), nil)
			return err
		}(),
		"openIssue":       func() error { _, err := Issues{S: s}.OpenIssue(gone, "p", "t", "d"); return err }(),
		"resolveIssue":    Issues{S: s}.ResolveIssue(gone, "p-1", "r"),
		"remove":          s.remove(gone, admin, store.Entity{ID: "e", Archetype: apigen.ArchetypeFeature.String()}),
		"reprioritize":    func() error { _, err := s.reprioritize(gone, admin, e, ptr("x"), nil); return err }(),
		"workspaces":      func() error { _, err := s.projectWorkspaces(gone, "p"); return err }(),
		"setColumn":       func() error { _, err := s.setColumn(gone, "e", nil, func(*row) {}); return err }(),
		"findTarget":      func() error { _, _, err := s.findTarget(gone, e); return err }(),
		"insertComment":   s.insertComment(gone, q, store.EntityComment{ID: "c", EntityID: "e"}, nil, nil),
		"requireWritable": s.requireWritable(gone, q, e),
	} {
		var he *app.HTTPError
		if err == nil || (errors.As(err, &he) && he.Status != http.StatusInternalServerError) {
			t.Errorf("%s: %v, want the database's error", name, err)
		}
	}
	if got := neededBy(gone, q, "e"); len(got) != 0 {
		t.Errorf("neededBy: %v", got)
	}
	if got := s.neededByQualified(gone, []string{"e"}); got != nil {
		t.Errorf("neededByQualified: %v", got)
	}
	if got := s.neededByQualified(gone, nil); got == nil || len(got) != 0 {
		t.Errorf("neededByQualified of none: %v", got)
	}
	if got := s.rootQualified(gone, "alpha", e, "r"); got != nil {
		t.Errorf("rootQualified: %s", *got)
	}
	if got := s.qualifiedWorks(gone, []string{"e"}); len(got) != 0 {
		t.Errorf("qualifiedWorks: %v", got)
	}
	if s.resumeHeld(gone, "e", "dev") {
		t.Error("resumeHeld resumed without a database")
	}
}
