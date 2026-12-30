package request

import (
	"os"
	"strings"
	"testing"
)

func TestEveryStateChange(t *testing.T) {
	states := []string{Draft, AwaitingApproval, Adding, Searching, Fetching, NotFound, Stuck, Ready, Declined, Expired, Cancelled, Failed}
	allowed := map[string]bool{}
	for _, pair := range strings.Fields(`
		draft>awaiting_approval draft>cancelled draft>expired
		awaiting_approval>adding awaiting_approval>declined awaiting_approval>expired awaiting_approval>cancelled
		adding>searching adding>failed adding>awaiting_approval
		failed>adding failed>declined failed>expired
		searching>downloading searching>ready searching>not_found searching>stuck searching>expired
		downloading>searching downloading>ready downloading>stuck downloading>expired
		not_found>downloading not_found>ready not_found>stuck not_found>expired
		stuck>searching stuck>downloading stuck>ready stuck>expired`) {
		allowed[pair] = true
	}
	for _, from := range states {
		for _, to := range states {
			if got := CanMove(from, to); got != allowed[from+">"+to] {
				t.Errorf("CanMove(%s, %s) = %v", from, to, got)
			}
		}
	}
	// Nothing reaches adding without somebody having been asked.
	for _, from := range states {
		if CanMove(from, Adding) && from != AwaitingApproval && from != Failed {
			t.Errorf("%s leads to adding", from)
		}
	}
}

func TestIndexMatchesActiveStates(t *testing.T) {
	sql, err := os.ReadFile("../store/migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	if want := "WHERE state IN ('" + strings.Join(Active, "', '") + "');"; !strings.Contains(string(sql), want) {
		t.Errorf("the unique index must say %s", want)
	}
}
