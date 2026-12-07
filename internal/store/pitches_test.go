package store_test

import (
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

const (
	pitchA = "00000000-0000-4000-8000-00000000000a"
	pitchB = "00000000-0000-4000-8000-00000000000b"
)

func newPitch(id, agent string, created int) store.InsertPitchParams {
	return store.InsertPitchParams{ID: id, ProjectID: "p", AgentName: agent, RepositoryID: "r", Route: "/w", Screenshot: "s",
		Kind: "DATA", Viewport: "PHONE", ManifestVersion: "1", Title: "t", CreatedBy: "sub", CreatedAt: at(created)}
}

func TestPitches(t *testing.T) {
	q := store.New(testkit.Database(t))
	if err := q.InsertPitch(bg, newPitch(pitchA, "ui", 0)); code(err) != foreignKeyViolation {
		t.Fatal("a pitch needs its project", err)
	}
	if err := q.InsertProject(bg, project("p", "p")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []store.InsertPitchParams{newPitch(pitchA, "ui", 0), newPitch(pitchB, "designer", 1)} {
		if err := q.InsertPitch(bg, p); err != nil {
			t.Fatal(err)
		}
	}
	for n := int32(1); n <= 2; n++ {
		if err := q.InsertPitchVersion(bg, store.InsertPitchVersionParams{PitchID: pitchA, Number: n, Html: "<p>", HtmlBytes: 3, CreatedAt: at(int(n))}); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.InsertPitchVersion(bg, store.InsertPitchVersionParams{PitchID: pitchA, Number: 1, Html: "x", CreatedAt: at(0)}); code(err) != uniqueViolation {
		t.Fatal(err)
	}
	if n, _ := q.LatestPitchVersion(bg, pitchA); n != 2 {
		t.Fatal(n)
	}
	if n, _ := q.LatestPitchVersion(bg, pitchB); n != 0 {
		t.Fatal(n)
	}
	if l, _ := q.LatestPitchVersions(bg, []string{pitchA, pitchB}); len(l) != 1 || l[0].PitchID != pitchA || l[0].Latest != 2 {
		t.Fatal(l)
	}
	if v, err := q.GetPitchVersion(bg, store.GetPitchVersionParams{PitchID: pitchA, Number: 2}); err != nil || v.Html != "<p>" {
		t.Fatal(v, err)
	}
	if l, _ := q.ListPitchVersionInfos(bg, pitchA); len(l) != 2 || l[0].Number != 1 || l[1].HtmlBytes != 3 {
		t.Fatal(l)
	}
	search := func(p store.SearchPitchesParams) (out []string) {
		p.ProjectID = "p"
		l, err := q.SearchPitches(bg, p)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range l {
			out = append(out, r.ID)
		}
		return out
	}
	if got := search(store.SearchPitchesParams{}); len(got) != 2 || got[0] != pitchB {
		t.Fatal(got)
	}
	if err := q.TouchPitch(bg, store.TouchPitchParams{ID: pitchA, UpdatedAt: at(5)}); err != nil {
		t.Fatal(err)
	}
	if got := search(store.SearchPitchesParams{}); got[0] != pitchA {
		t.Fatal(got)
	}
	if got := search(store.SearchPitchesParams{AgentName: ptr("designer"), RepositoryID: ptr("r"), Route: ptr("/w"), Screenshot: ptr("s")}); len(got) != 1 || got[0] != pitchB {
		t.Fatal(got)
	}
	if err := q.ArchivePitch(bg, store.ArchivePitchParams{ID: pitchB, ArchivedAt: ptr(at(9))}); err != nil {
		t.Fatal(err)
	}
	if got := search(store.SearchPitchesParams{}); len(got) != 1 {
		t.Fatal(got)
	}
	if got := search(store.SearchPitchesParams{IncludeArchived: true}); len(got) != 2 || got[0] != pitchB {
		t.Fatal(got)
	}
	if p, _ := q.GetPitchForUpdate(bg, pitchB); p.ArchivedAt == nil || !p.UpdatedAt.Equal(at(9)) {
		t.Fatal(p)
	}
	if p, _ := q.GetPitch(bg, pitchA); p.CreatedBy != "sub" || !p.CreatedAt.Equal(at(0)) {
		t.Fatal(p)
	}
	// Deleting the project removes its pitches and their versions.
	if _, err := q.DeleteProject(bg, "p"); err != nil {
		t.Fatal(err)
	}
	if l, _ := q.ListPitchVersionInfos(bg, pitchA); len(l) != 0 {
		t.Fatal(l)
	}
}
