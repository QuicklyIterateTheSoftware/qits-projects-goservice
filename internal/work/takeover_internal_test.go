package work

import (
	"errors"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// A write whose item gets another holder each time ends with a 409, and any
// other answer ends it at once.
func TestJudgedAgainEnds(t *testing.T) {
	tries := 0
	_, err := judgedAgain(func() (int, error) { tries++; return 0, errHolderMoved })
	var he *app.HTTPError
	if tries != holderTries || !errors.As(err, &he) || he.Status != 409 {
		t.Fatalf("%d tries: %v", tries, err)
	}
	other := errors.New("other")
	tries = 0
	if _, err := judgedAgain(func() (int, error) { tries++; return 0, other }); tries != 1 || !errors.Is(err, other) {
		t.Fatalf("%d tries: %v", tries, err)
	}
	tries = 0
	got, err := judgedAgain(func() (int, error) {
		if tries++; tries < holderTries {
			return 0, errHolderMoved
		}
		return 7, nil
	})
	if got != 7 || err != nil {
		t.Fatalf("%d %v", got, err)
	}
}
