package repostub_test

import (
	"context"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/repostub"
)

func TestStub(t *testing.T) {
	s := repostub.Stub{GithostURL: "https://githost.example.test"}
	row, err := s.CreateWrapper(context.Background(), "p1", "demo", "")
	if err != nil || row.Name != "demo-demo" || row.BackupURL != nil ||
		row.CloneURL != "https://githost.example.test/git/demo/demo-demo" {
		t.Fatalf("%+v %v", row, err)
	}
	if row, _ := s.CreateWrapper(context.Background(), "p1", "demo", "https://up.example.test/x.git"); row.BackupURL == nil {
		t.Fatal("upstream lost")
	}
	if err := s.DeleteProjectRepositories(context.Background(), "p1", "demo"); err != nil {
		t.Fatal(err)
	}
}
