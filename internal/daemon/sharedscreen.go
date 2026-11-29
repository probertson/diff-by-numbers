package daemon

import "slices"

// Some screens every window open on a review shows at once, as each shows the
// stop dbn holds (#204): opening one in any window opens it in every window,
// and leaving it leaves it in every window. A TUI window reports the screen
// it opens or leaves (/screen), and a page takes the action that opens or
// leaves it; dbn holds the screen, with what it shows, and every window
// follows it from the view it polls or the stop it fetches. A change to the
// screen counts as a move (MovesWire), so a window can tell news of it from a
// view read before its own change reached dbn.

// sharedScreens are the screens every window shows at once.
var sharedScreens = []Screen{ScreenList, ScreenConclusion, ScreenHandOffCheck}

// shared reports whether every window shows the screen at once.
func (s Screen) shared() bool { return slices.Contains(sharedScreens, s) }

// showScreen puts the review on a screen, which every window shows where it
// is one they share, redraws its pages, and answers how many moves the review
// has had. A page choosing from its dock leaves the choice for a shared
// screen opened elsewhere, which takes the whole page. The Hand Off check
// remembers the screen it was opened from.
func (d *Daemon) showScreen(reviewID string, shown ScreenWire) int {
	var was Screen
	moves := d.places.move(reviewID, func(place *pagePlace) {
		was = place.screen
		if shown.Screen == ScreenHandOffCheck && was != ScreenHandOffCheck {
			place.checkedFrom = was
		}
		place.screen, place.list = shown.Screen, nil
		if shown.Screen.shared() {
			place.list = shown.List
		}
	})
	if shown.Screen.shared() && shown.Screen != was {
		d.windows.leaveChoices(reviewID)
	}
	d.changed(reviewID)
	return moves
}

// sharedScreen is the screen every window shows, as the view hands it on, or
// nil on any screen they do not share.
func (place pagePlace) sharedScreen() *ScreenWire {
	if !place.screen.shared() {
		return nil
	}
	return &ScreenWire{Screen: place.screen, List: place.list}
}
