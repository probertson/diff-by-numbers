package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// onScreen is the view a poll brings once another window has shown screen on
// review a1, on its last Step: moves changes in all. On ScreenReview the view
// names no screen every window shows.
func onScreen(screen daemon.Screen, moves int, questions ...daemon.QuestionWire) *daemon.ViewWire {
	view := polled(tallStep(), moves)
	view.Position, view.StepCount = 2, 2
	view.Questions = questions
	if screen != daemon.ScreenReview {
		view.Screen = &daemon.ScreenWire{Screen: screen}
	}
	return view
}

func TestTheChecksDraftInAnotherWindowIsListed(t *testing.T) {
	m, rec := checkingModel(t, modeReview)
	m.window = "WINDOW-this"
	m.view.Drafts = []daemon.DraftWire{{Window: "WINDOW-this"}, {Window: "page-1", Page: true}}

	checking := press(m, "h")

	if checking.mode != modeUnanswered || rec.sent("/finish") {
		t.Fatalf("expected the draft in another window to be listed before a Hand Off, got mode %v", checking.mode)
	}
	if out := checking.handOffCheckView(); !strings.Contains(out, "A draft is open in another window") {
		t.Errorf("expected the check to warn of the draft in another window, got:\n%s", out)
	}
}

func TestADraftOnlyInThisWindowIsNotListed(t *testing.T) {
	m, rec := checkingModel(t, modeReview)
	m.window = "WINDOW-this"
	m.view.Drafts = []daemon.DraftWire{{Window: "WINDOW-this"}}

	after := press(m, "h")

	if after.mode != modeDone || !rec.sent("/finish") {
		t.Errorf("expected nothing outstanding to hand off at once, got mode %v", after.mode)
	}
}

func TestAWindowFollowsTheCheckOpenedAndLeftInAnotherWindow(t *testing.T) {
	for _, from := range []mode{modeReview, modeConclusion} {
		m, _ := checkingModel(t, from)
		m.openReview = "a1"
		question := onStep(1, 1, "QUESTION-open", "")

		m = catchUp(m, onScreen(daemon.ScreenHandOffCheck, 1, question))

		if m.mode != modeUnanswered {
			t.Fatalf("expected the window to show the check opened elsewhere, got mode %v", m.mode)
		}
		back := daemon.ScreenReview
		if from == modeConclusion {
			back = daemon.ScreenConclusion
		}
		m = catchUp(m, onScreen(back, 2, question))
		if m.mode != from {
			t.Errorf("expected the window back where it was once the check was left elsewhere, got mode %v", m.mode)
		}
	}
}

func TestAWindowFollowsTheConclusionScreenAndAResume(t *testing.T) {
	m, _ := checkingModel(t, modeReview)
	m.openReview = "a1"

	m = catchUp(m, onScreen(daemon.ScreenConclusion, 1))
	if m.mode != modeConclusion {
		t.Fatalf("expected the window on the conclusion screen reached elsewhere, got mode %v", m.mode)
	}
	handedOff := onScreen(daemon.ScreenReview, 2)
	handedOff.Finished = true
	m = catchUp(m, handedOff)
	if m.mode != modeDone {
		t.Fatalf("expected the window on the handed-off screen, got mode %v", m.mode)
	}

	m = catchUp(m, onScreen(daemon.ScreenReview, 3))

	if m.mode != modeReview {
		t.Errorf("expected the window back reviewing once resumed elsewhere, got mode %v", m.mode)
	}
}

// The window that opens the check says so, for every other window to follow.
func TestOpeningTheCheckIsReported(t *testing.T) {
	m, _ := checkingModel(t, modeReview, onStep(1, 1, "QUESTION-open", ""))
	m.openReview = "a1"
	var reported []daemon.Screen
	m.screenReport = func(_ string, screen daemon.ScreenWire) int {
		reported = append(reported, screen.Screen)
		return 0
	}

	checking := press(m, "h")
	after, _ := checking.Update(tea.KeyMsg{Type: tea.KeyEsc})

	if after.(model).mode != modeReview || len(reported) != 2 ||
		reported[0] != daemon.ScreenHandOffCheck || reported[1] != daemon.ScreenReview {
		t.Errorf("expected the check reported opened and then left, got %q", reported)
	}
}
