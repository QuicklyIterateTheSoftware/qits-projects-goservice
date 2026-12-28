package agentdefaults

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
)

//go:embed testdata/shipped.txt
var shippedTexts string

// TestEveryShippedTextRollsForward: a stored text that no rollout knows reads as edited by a person, and no
// release replaces it any more. That happened to the desk's brief when two branches changed it, were merged,
// and one of them was released first (qits-5513).
func TestEveryShippedTextRollsForward(t *testing.T) {
	rollouts := map[string]Rollout{"AgentSurfaceDefaults/DELIVERY_DESK_PROMPT.txt": DeliveryDeskRollout()}
	for _, r := range BriefRollouts() {
		switch r.Surface {
		case EpicChat:
			rollouts["AgentSurfaceDefaults/AGENT_DESK_BRIEF.txt"] = r
		case TicketDispatch:
			rollouts["AgentSurfaceDefaults/COMPOSED_RUN_PROMPT.txt"] = r
		case ProjectUIBuilder:
			rollouts["AgentSurfaceDefaults/UI_BUILDER_PROMPT.txt"] = r
		case ProjectAgent:
			rollouts["AgentSurfaceDefaults/PROJECT_AGENT_PROMPT.txt"] = r
		}
	}
	for _, r := range GuideRollouts() {
		for _, file := range guideFiles(t) {
			if text("DevelopmentGuideDefaults", strings.TrimSuffix(path.Base(file), ".txt")) == r.Current {
				rollouts[file] = r
			}
		}
	}
	if len(rollouts) != 5+len(GuideRollouts()) {
		t.Fatalf("not every rollout has its text: %d", len(rollouts))
	}

	kept := map[string]string{} // the files under texts/ by their sum
	if err := fs.WalkDir(texts, "texts", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := texts.ReadFile(p)
		// A text that is a previous one under two names is the same text.
		kept[sumOf(b)] = strings.TrimSuffix(strings.TrimPrefix(p, "texts/"), ".txt")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	listed := map[string]string{} // the newest sum of each file
	for line := range strings.Lines(shippedTexts) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		sum, file, ok := strings.Cut(strings.TrimSpace(line), "  ")
		r, known := rollouts[file]
		if !ok || !known {
			t.Errorf("testdata/shipped.txt: %q names no text of a rollout", line)
			continue
		}
		listed[file] = sum
		name, there := kept[sum]
		if !there {
			t.Errorf("%s was %.12s once, and no file under texts/ keeps that. Add it as a previous text (git log -- %s)", file, sum, file)
			continue
		}
		if name+".txt" == file {
			continue // the current one
		}
		for _, f := range forms(path.Dir(name), path.Base(name)) {
			// The brief of a composed run is stored with another one after it.
			if !slices.ContainsFunc(r.Previous, func(p string) bool { return p == f || strings.HasPrefix(p, f+"\n\n") }) && f != r.Current {
				t.Errorf("%s was the text of %s once, and is no previous text of the rollout of %s", name, file, r.Surface)
			}
		}
	}
	for file := range rollouts {
		b, err := texts.ReadFile("texts/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if listed[file] != sumOf(b) {
			t.Errorf("%s changed: add this line at the end of testdata/shipped.txt\n%s  %s", file, sumOf(b), file)
		}
	}
}

func sumOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func guideFiles(t *testing.T) []string {
	t.Helper()
	files, err := fs.Glob(texts, "texts/DevelopmentGuideDefaults/*.txt")
	if err != nil {
		t.Fatal(err)
	}
	for i := range files {
		files[i] = strings.TrimPrefix(files[i], "texts/")
	}
	return files
}
