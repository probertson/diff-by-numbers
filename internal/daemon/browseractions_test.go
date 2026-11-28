package daemon_test

import (
	"testing"

	"github.com/probertson/diff-by-numbers/internal/daemon"
	"github.com/probertson/diff-by-numbers/internal/present"
)

// Every action the page offers is one the daemon takes for it, so an action
// added to the list fails here until the page handles it, as it fails the
// TUI's half of this test until the TUI does.
func TestEveryActionThePageOffersHasAHandler(t *testing.T) {
	for _, action := range present.Actions {
		if daemon.PageOffers(action.ID) && !daemon.PageHandles(action.ID) {
			t.Errorf("the page offers %q but the daemon has no handler for it", action.ID)
		}
	}
}

// Leaving the Review, and opening the page, are the TUI's alone: the page
// leaves their keys to the browser.
func TestThePageLeavesTheTUIsOwnActionsToTheBrowser(t *testing.T) {
	for _, id := range []present.ActionID{present.Inbox, present.OpenPage, present.Exit, present.Interrupt} {
		if daemon.PageOffers(id) {
			t.Errorf("expected the page not to offer %q", id)
		}
	}
}
