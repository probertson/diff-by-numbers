package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// listedComment is a Comment on line n of tallStep.
func listedComment(id, n int, note string) daemon.CommentWire {
	return daemon.CommentWire{
		ID: id, Step: 1, File: "revision.go", Location: fmt.Sprintf("revision.go:%d", n),
		Segments: []daemon.SegmentWire{{Side: "new", FirstLine: n, LastLine: n}}, Note: note,
	}
}

// onTheList is the view a poll brings once another window has opened the
// Comment List, showing comments, with moves changes in all.
func onTheList(moves int, list daemon.ListWire, comments ...daemon.CommentWire) *daemon.ViewWire {
	view := polled(tallStep(), moves)
	view.Comments = comments
	view.Screen = &daemon.ScreenWire{Screen: daemon.ScreenList, List: &list}
	return view
}

func TestAWindowOpensTheCommentListOpenedInAnotherWindow(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	view := onTheList(1, daemon.ListWire{From: daemon.ScreenReview, At: 1},
		listedComment(1, 2, "NOTE-first"), listedComment(2, 5, "NOTE-second"))

	m = catchUp(m, view)

	if m.mode != modeList {
		t.Fatalf("expected the window on the Comment List, got mode %d", m.mode)
	}
	if line := lineWith(t, ansi.Strip(m.View()), "Step 1  revision.go:5"); !strings.Contains(line, "▸") {
		t.Errorf("expected the list's cursor on the second Comment, as the other window left it, got %q", line)
	}
}

func TestAWindowFollowsTheListNarrowedToALine(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	only := &daemon.ListFilterWire{File: "revision.go", Rows: []daemon.ListedRowWire{{Side: "new", Line: 5}}}
	view := onTheList(1, daemon.ListWire{From: daemon.ScreenReview, Only: only},
		listedComment(1, 2, "NOTE-elsewhere"), listedComment(2, 5, "NOTE-here"))

	m = catchUp(m, view)

	out := ansi.Strip(m.View())
	if !strings.Contains(out, "1 Comment on revision.go:5") || strings.Contains(out, "NOTE-elsewhere") {
		t.Errorf("expected the list narrowed to line 5, got:\n%s", out)
	}
}

func TestAWindowLeavesTheListLeftInAnotherWindow(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	m = catchUp(m, onTheList(1, daemon.ListWire{From: daemon.ScreenReview}))

	m = catchUp(m, polled(tallStep(), 2))

	if m.mode != modeReview {
		t.Errorf("expected the window back on the Step, got mode %d", m.mode)
	}
}

// A Revision Round puts every window back on the review, off the Comment
// List, as dbn counts one more move.
func TestAWindowLeavesTheListForARevisionRound(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	m = catchUp(m, onTheList(1, daemon.ListWire{From: daemon.ScreenReview}))
	revision := polled(tallStep(), 2)
	revision.Posting, revision.Round = 2, 2

	m = catchUp(m, revision)

	if m.mode != modeReview {
		t.Errorf("expected the window back on the review, got mode %d", m.mode)
	}
}

func TestAWindowWritingANoteHoldsStillWhenTheListOpensElsewhere(t *testing.T) {
	m, _, _ := draftingModel(t)
	m = press(m, "c")

	m = catchUp(m, onTheList(1, daemon.ListWire{From: daemon.ScreenReview}))

	if m.mode != modeNote {
		t.Errorf("expected the note left open, got mode %d", m.mode)
	}
}

func TestOpeningTheListIsReportedForEveryWindow(t *testing.T) {
	m, _ := followedModel(t, tallStep())
	var reported []daemon.ScreenWire
	m.screenReport = func(_ string, report daemon.ScreenWire) int {
		reported = append(reported, report)
		return 0
	}

	m = press(m, "l")
	press(m, "esc")

	if len(reported) != 2 || reported[0].Screen != daemon.ScreenList || reported[0].List == nil ||
		reported[0].List.From != daemon.ScreenReview || reported[1].Screen != daemon.ScreenReview {
		t.Errorf("expected the list reported opened from the review and then left, got %+v", reported)
	}
}
