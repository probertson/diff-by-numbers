package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/probertson/diff-by-numbers/internal/cursor"
	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// readingReports stands in for dbn's /reading: it records each set of reading
// aids the TUI reports, in order.
type readingReports struct {
	sent []daemon.ReadingWire
}

// followingModel is review a1 open on Step 1 showing step, as followedModel is,
// recording the reading aids it reports too. Its daemon expands an
// Acknowledgement into ackExpansion.
func followingModel(t *testing.T, step *daemon.StepWire) (model, *readingReports) {
	t.Helper()
	m, _ := followedModel(t, step)
	m.client.base = expandServer(t).URL
	readings := &readingReports{}
	m.readingReport = func(_ string, reading daemon.ReadingWire) int {
		readings.sent = append(readings.sent, reading)
		return 0
	}
	return m, readings
}

// polled is the view of review a1 on Step 1 showing step, as a poll brings it
// once another window has changed the review's cursor or reading aids: moves
// changes in all.
func polled(step *daemon.StepWire, moves int) *daemon.ViewWire {
	return &daemon.ViewWire{Posted: true, ReviewID: "a1", Position: 1, StepCount: 1, Step: step, Moves: moves}
}

// onLine is the review's cursor on line n of a Step's first Excerpt, new side.
func onLine(n int) *daemon.ReviewCursorWire {
	return &daemon.ReviewCursorWire{
		CursorWire: daemon.CursorWire{Step: 1, Excerpt: 0, Side: "new", Line: n},
		At:         &daemon.SpotWire{Kind: "code", Acknowledgement: -1, Excerpt: 0, Side: "new", Line: n},
	}
}

func catchUp(m model, view *daemon.ViewWire) model {
	after, _ := m.Update(refreshMsg{view: view, polled: true})
	return after.(model)
}

func TestAWindowFollowsACursorMovedInAnotherWindow(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	view := polled(tallStep(), 1)
	view.Cursor = onLine(12)

	m = catchUp(m, view)

	if got := m.cursor.Current().Number; got != 12 {
		t.Fatalf("expected the cursor moved to line 12, got line %d", got)
	}
	if line := lineWith(t, ansi.Strip(drawnStep(m)), "code line 12"); !strings.Contains(line, "▸") {
		t.Errorf("expected the cursor drawn on line 12, got %q", line)
	}
}

func TestAWindowFollowsASelectionMadeInAnotherWindow(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	view := polled(tallStep(), 1)
	view.Cursor = onLine(5)
	view.Cursor.Anchor = onLine(3).At

	m = catchUp(m, view)

	run, ok := m.cursor.Selection()
	if !ok || run.Start.Line != 3 || run.End.Line != 5 {
		t.Errorf("expected lines 3 to 5 selected, got %+v (%v)", run, ok)
	}
}

func TestAMoveInAnotherWindowClearsASelectionInProgress(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	m = press(press(m, "v"), "down")
	view := polled(tallStep(), 1)
	view.Cursor = onLine(8)

	m = catchUp(m, view)

	if m.cursor.Selecting() {
		t.Error("expected the selection cleared by the move made elsewhere")
	}
	if got := m.cursor.Current().Number; got != 8 {
		t.Errorf("expected the cursor moved to line 8, got line %d", got)
	}
}

// A view read before this window's own latest move is behind it, so it is not
// followed back to where the cursor was.
func TestAWindowDoesNotFollowAViewOlderThanItsOwnMove(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	m.cursorReport = func(string, daemon.ReviewCursorWire) int { return 4 }
	m = press(m, "down")
	view := polled(tallStep(), 3)
	view.Cursor = onLine(1)

	m = catchUp(m, view)

	if got := m.cursor.Current().Number; got != 2 {
		t.Errorf("expected the cursor left on line 2, where this window moved it, got line %d", got)
	}
}

func TestAWindowExpandsAnAcknowledgementExpandedInAnotherWindow(t *testing.T) {
	m, _ := followingModel(t, ackStep())
	view := polled(ackStep(), 2)
	view.Reading = &daemon.ReadingWire{Step: 1, Expanded: []int{0}}
	view.Cursor = &daemon.ReviewCursorWire{
		CursorWire: daemon.CursorWire{Step: 1, Excerpt: -1},
		At:         &daemon.SpotWire{Kind: "code", Acknowledgement: 0, Excerpt: 0, Side: "new", Line: 3},
	}

	m = catchUp(m, view)

	if !m.cursor.IsExpanded(0) {
		t.Fatal("expected the Acknowledgement expanded here too")
	}
	if line := m.cursor.Current(); line.Ack != 0 || line.Number != 3 {
		t.Errorf("expected the cursor in the expansion on line 3, got %+v", line)
	}
}

func TestAWindowCollapsesAnAcknowledgementCollapsedInAnotherWindow(t *testing.T) {
	m, _ := followingModel(t, ackStep())
	m = press(press(m, "down"), "x")
	view := polled(ackStep(), 5)
	view.Reading = &daemon.ReadingWire{Step: 1}

	m = catchUp(m, view)

	if m.cursor.IsExpanded(0) {
		t.Error("expected the Acknowledgement collapsed here too")
	}
	if line := m.cursor.Current(); line.Kind != cursor.Stop {
		t.Errorf("expected the cursor back on the Acknowledgement's stop, got %+v", line)
	}
}

func TestAWindowShowsTheSourceWhenAnotherWindowDoes(t *testing.T) {
	m, _ := followingModel(t, twoParagraphs())
	view := polled(twoParagraphs(), 1)
	view.Reading = &daemon.ReadingWire{Step: 1, Source: true}

	m = catchUp(m, view)

	if !m.showSource || !m.cursor.Source() {
		t.Error("expected the Document shown as source here too")
	}
}

// The source view holds for the whole review, so a window follows it however
// many Steps ago another window switched it.
func TestAWindowShowsTheSourceSwitchedOnAnotherStep(t *testing.T) {
	m, _ := followingModel(t, twoParagraphs())
	view := polled(twoParagraphs(), 1)
	view.Reading = &daemon.ReadingWire{Step: 2, Source: true}

	m = catchUp(m, view)

	if !m.showSource || !m.cursor.Source() {
		t.Error("expected the Document shown as source here too")
	}
}

func TestWrapStaysWithTheWindowItWasSetIn(t *testing.T) {
	m, readings := followingModel(t, tallStep())

	m = press(m, "w")
	view := polled(tallStep(), 1)
	view.Reading = &daemon.ReadingWire{Step: 1}
	m = catchUp(m, view)

	if !m.wrapAll {
		t.Error("expected wrapping every line kept in this window")
	}
	if len(readings.sent) != 0 {
		t.Errorf("expected wrapping reported as no reading aid, got %+v", readings.sent)
	}
}

// Every other window follows this one's reading aids, so it reports each
// change it makes to them.
func TestExpandingAndShowingTheSourceAreReported(t *testing.T) {
	m, readings := followingModel(t, docAndCodeStep())
	m.client = docAndCodeModel(t).client // expands into a Document, which s can show as source

	m = press(press(m, "down"), "x")
	press(m, "s")

	want := []daemon.ReadingWire{{Step: 1, Expanded: []int{0}}, {Step: 1, Expanded: []int{0}, Source: true}}
	if len(readings.sent) != len(want) {
		t.Fatalf("expected %d reports, got %+v", len(want), readings.sent)
	}
	for i, got := range readings.sent {
		if got.Step != want[i].Step || got.Source != want[i].Source || len(got.Expanded) != 1 || got.Expanded[0] != 0 {
			t.Errorf("expected report %d to be %+v, got %+v", i, want[i], got)
		}
	}
}

// Every other window follows this one's cursor by the row it rests on and
// where its selection began.
func TestASelectionIsReportedWithTheRowItBeganAt(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	var sent daemon.ReviewCursorWire
	m.cursorReport = func(_ string, at daemon.ReviewCursorWire) int { sent = at; return 0 }

	press(press(m, "v"), "down")

	if sent.At == nil || *sent.At != *onLine(2).At {
		t.Errorf("expected the cursor reported resting on line 2, got %+v", sent.At)
	}
	if sent.Anchor == nil || *sent.Anchor != *onLine(1).At {
		t.Errorf("expected the selection reported begun on line 1, got %+v", sent.Anchor)
	}
}
