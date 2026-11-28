package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// otherStep is a second Step to walk away to.
func otherStep() *daemon.StepWire {
	return oneLineStep("elsewhere")
}

// arrive delivers the daemon's view of a position, as the once-a-second refresh
// does after the Reviewer navigates.
func arrive(m model, posting, position int, step *daemon.StepWire) model {
	view := &daemon.ViewWire{Posted: true, Posting: posting, Position: position, StepCount: 2, Step: step}
	after, _ := m.Update(refreshMsg{view: view})
	return after.(model)
}

func walkAwayAndBack(m model, step *daemon.StepWire) model {
	m = arrive(m, 1, 2, otherStep())
	return arrive(m, 1, 1, step)
}

func memoryModel(t *testing.T, step *daemon.StepWire) model {
	t.Helper()
	m := model{client: client{base: expandServer(t).URL, review: "a1"}, mode: modeReview}
	return arrive(m, 1, 1, step)
}

func TestReturningToAStepPutsTheCursorWhereItWasLeft(t *testing.T) {
	step := tallStep()
	m := memoryModel(t, step)
	for i := 0; i < 25; i++ {
		m = press(m, "down")
	}

	m = walkAwayAndBack(m, step)

	if got := m.cursor.Current().Number; got != 26 {
		t.Errorf("expected the cursor back on line 26, got line %d", got)
	}
}

func TestAStepIsFreshTheFirstTimeItIsVisited(t *testing.T) {
	m := memoryModel(t, otherStep())

	m = arrive(m, 1, 2, tallStep())

	if m.cursor.At() != 0 {
		t.Errorf("expected a first visit to start at the top, got index %d", m.cursor.At())
	}
}

func TestReturningToAStepKeepsItsAcknowledgementsExpanded(t *testing.T) {
	step := ackStep()
	m := press(press(memoryModel(t, step), "down"), "x") // expand, cursor on its first row
	m = press(m, "down")

	m = walkAwayAndBack(m, step)

	if !m.cursor.IsExpanded(0) {
		t.Fatal("expected the Acknowledgement still expanded")
	}
	line := m.cursor.Current()
	if line.Ack != 0 || line.Side != "new" || line.Number != 2 {
		t.Errorf("expected the cursor back inside the expansion, got %+v", line)
	}
}

func TestLeavingAStepDropsASelection(t *testing.T) {
	step := tallStep()
	m := press(memoryModel(t, step), "v")

	m = walkAwayAndBack(m, step)

	if m.cursor.Selecting() {
		t.Error("expected a selection not to survive leaving the Step")
	}
}

func TestANewRoundForgetsHowStepsWereLeft(t *testing.T) {
	step := ackStep()
	m := press(press(memoryModel(t, step), "down"), "x")
	m = arrive(m, 1, 2, otherStep())

	m = arrive(m, 2, 1, step) // a Revision Round, back on Step 1

	if m.cursor.IsExpanded(0) || m.cursor.At() != 0 {
		t.Errorf("expected Step 1 fresh in the new Round, got cursor %d, expanded %v", m.cursor.At(), m.cursor.IsExpanded(0))
	}
}

func TestARestartedDaemonsRoundForgetsHowStepsWereLeft(t *testing.T) {
	// A fresh daemon counts its postings from the start again, so the same posting
	// number under a different review id is still a different Round.
	step := ackStep()
	m := press(press(memoryModel(t, step), "down"), "x")
	m = arrive(m, 1, 2, otherStep())
	view := &daemon.ViewWire{Posted: true, Posting: 1, ReviewID: "restarted", Position: 1, StepCount: 2, Step: step}

	after, _ := m.Update(refreshMsg{view: view})

	if after.(model).cursor.IsExpanded(0) {
		t.Error("expected Step 1 fresh under the restarted daemon's review")
	}
}

func TestResizingKeepsTheCursorWhereItIs(t *testing.T) {
	m := memoryModel(t, tallStep())
	m = press(press(m, "down"), "down")

	after, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	if got := after.(model).cursor.At(); got != 2 {
		t.Errorf("expected a resize to leave the cursor on index 2, got %d", got)
	}
}
