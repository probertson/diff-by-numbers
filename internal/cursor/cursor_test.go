package cursor_test

import (
	"testing"

	"github.com/probertson/diff-by-numbers/internal/cursor"
)

// fourLines is a Step of one Excerpt of four changed lines of code.
func fourLines() cursor.Step {
	return cursor.Step{Excerpts: []cursor.Excerpt{{Lines: []cursor.Line{
		{Number: 1, Side: "new", Text: "one", Changed: true},
		{Number: 2, Side: "new", Text: "two", Changed: true},
		{Number: 3, Side: "new", Text: "three", Changed: true},
		{Number: 4, Side: "new", Text: "four", Changed: true},
	}}}}
}

// twoExcerpts is a Step whose code lines run across an Excerpt boundary, so a
// test can push a selection at it.
func twoExcerpts() cursor.Step {
	return cursor.Step{Excerpts: []cursor.Excerpt{
		{Lines: []cursor.Line{
			{Number: 1, Side: "new", Text: "one", Changed: true},
			{Number: 2, Side: "new", Text: "two", Changed: true},
		}},
		{Lines: []cursor.Line{
			{Number: 1, Side: "new", Text: "three", Changed: true},
			{Number: 2, Side: "new", Text: "four", Changed: true},
		}},
	}}
}

// acknowledged is a Step with one narrated line and one Acknowledgement, so a
// test can walk from the Step's own code onto the Acknowledgement.
func acknowledged() cursor.Step {
	return cursor.Step{
		Excerpts: []cursor.Excerpt{{Lines: []cursor.Line{
			{Number: 1, Side: "new", Text: "narrated", Changed: true},
		}}},
		Acknowledgements: 1,
	}
}

// expansion is what the daemon expands acknowledged's Acknowledgement into: a
// unified edit of one file, then a binary it cannot show.
func expansion() map[int][]cursor.Excerpt {
	return map[int][]cursor.Excerpt{0: {
		{Lines: []cursor.Line{
			{Number: 2, Side: "old", Text: "old generated", Changed: true},
			{Number: 2, Side: "new", Text: "new generated", Changed: true},
			{Number: 3, Side: "new", Text: "more generated", Changed: true},
		}},
		{},
	}}
}

// signposted is a Step whose first row is a signpost and whose rest is code.
func signposted() cursor.Step {
	return cursor.Step{Excerpts: []cursor.Excerpt{{Lines: []cursor.Line{
		{Number: 1, Side: "old", Text: "⋯ replaces old 1-6, shown in Step 1", Signpost: true},
		{Number: 4, Side: "new", Text: "code line 4", Changed: true},
		{Number: 5, Side: "new", Text: "code line 5", Changed: true},
	}}}}
}

func TestExtendAnchorsThenGrowsTheSelection(t *testing.T) {
	// shift+arrow should behave like an editor: the first extend drops an anchor at
	// the cursor and moves, and each further extend grows the range from that anchor.
	cur := cursor.New(fourLines(), nil, false) // cursor at line 1, no selection

	cur.Extend(1)
	cur.Extend(1)

	run, ok := cur.Selection()
	if !ok {
		t.Fatal("expected a valid selection after extending")
	}
	if run.Start.Line != 1 || run.End.Line != 3 || run.Rows != 3 {
		t.Errorf("expected the selection to span lines 1-3, got %d-%d over %d rows", run.Start.Line, run.End.Line, run.Rows)
	}
}

func TestExtendKeepsTheAnchorWhenReversingDirection(t *testing.T) {
	cur := cursor.New(fourLines(), nil, false)
	cur.Move(2) // start on line 3

	cur.Extend(-1) // anchor at line 3, move up to line 2

	run, ok := cur.Selection()
	if !ok {
		t.Fatal("expected a valid selection after extending up")
	}
	if run.Start.Line != 2 || run.End.Line != 3 {
		t.Errorf("expected the selection to span lines 2-3, got %d-%d", run.Start.Line, run.End.Line)
	}
}

func TestASelectionCannotGrowPastTheExcerptItAnchoredIn(t *testing.T) {
	// A Comment anchors inside one Excerpt, so the movement that would carry
	// the selection out of it is refused rather than allowed and rejected later (#57).
	cur := cursor.New(twoExcerpts(), nil, false)
	cur.Extend(1) // anchor on the first file's line 1, move to its line 2 — the last row of the Excerpt

	blocked := cur.Extend(1) // would cross into the second file

	if !blocked {
		t.Error("expected the extend across the Excerpt boundary to be refused")
	}
	run, ok := cur.Selection()
	if !ok {
		t.Fatal("expected the selection to survive the refused movement")
	}
	if run.Excerpt != 0 || run.Rows != 2 {
		t.Errorf("expected the selection to stay at 2 rows of Excerpt 0, got %+v", run)
	}
}

func TestARefusedExtendLeavesNoSelectionBehind(t *testing.T) {
	// shift+arrow drops its anchor before it knows whether it may move. When the
	// move is refused, the Reviewer must not be left holding a selection they never
	// made — which would silently clamp their plain arrows too.
	cur := cursor.New(twoExcerpts(), nil, false)
	cur.Move(1) // the last row of the first Excerpt, nothing selected

	blocked := cur.Extend(1)

	if !blocked {
		t.Fatal("expected the extend across the Excerpt boundary to be refused")
	}
	if cur.Selecting() {
		t.Error("expected a refused extend to leave the Reviewer unselected")
	}
}

func TestPlainMovementIsClampedTooWhileASelectionIsAlive(t *testing.T) {
	// Selection is modal here: plain arrows grow it just as shift+arrow does, so
	// they meet the same boundary.
	cur := cursor.New(twoExcerpts(), nil, false)
	cur.ToggleSelect() // anchor on the first file's line 1
	cur.Move(1)        // to its line 2

	blocked := cur.Move(1)

	if !blocked {
		t.Error("expected the plain movement across the boundary to be refused")
	}
	if cur.At() != 1 {
		t.Errorf("expected the cursor to stay on the last row of the Excerpt, got row %d", cur.At())
	}
}

func TestTheCursorCrossesExcerptsFreelyWithNoSelection(t *testing.T) {
	// The clamp belongs to a live selection, not to the key: reading is unrestricted.
	cur := cursor.New(twoExcerpts(), nil, false)
	cur.Move(1)

	blocked := cur.Move(1)

	if blocked {
		t.Error("expected an unselected cursor to cross the Excerpt boundary")
	}
	if got := cur.Current().Excerpt; got != 1 {
		t.Errorf("expected the cursor to reach the second Excerpt, got Excerpt %d", got)
	}
}

func TestASelectionMayCrossFromTheBeforeSideToTheAfterSide(t *testing.T) {
	// The Reviewer reads one interleaved block, so a point about a removal and its
	// replacement is one selection, not two (#57).
	step := cursor.Step{Excerpts: []cursor.Excerpt{{Lines: []cursor.Line{
		{Number: 1, Side: "new", Text: "reference one"},
		{Number: 2, Side: "old", Text: "the old guard", Changed: true},
		{Number: 2, Side: "new", Text: "the new guard", Changed: true},
		{Number: 3, Side: "new", Text: "and its helper", Changed: true},
	}}}}
	cur := cursor.New(step, nil, false)
	cur.Move(1) // the removed row

	cur.Extend(1)
	cur.Extend(1)

	run, ok := cur.Selection()
	if !ok {
		t.Fatal("expected a selection crossing the sides to be anchorable")
	}
	if run.Start != (cursor.RowRef{Side: "old", Line: 2}) || run.End != (cursor.RowRef{Side: "new", Line: 3}) {
		t.Errorf("expected the run to reach from the removed row to the last added row, got %+v", run)
	}
	if run.Rows != 3 {
		t.Errorf("expected the run to span 3 rows, got %d", run.Rows)
	}
}

func TestACollapsedAcknowledgementIsACursorStop(t *testing.T) {
	cur := cursor.New(acknowledged(), nil, false)

	cur.Move(1)

	if row := cur.Current(); row.Kind != cursor.Stop || row.Ack != 0 {
		t.Fatalf("expected the cursor to land on the Acknowledgement's stop, got %+v", row)
	}
}

func TestTheCursorSkipsAnOpaqueChangeInAnExpansion(t *testing.T) {
	step := acknowledged()
	step.Acknowledgements = 2
	cur := cursor.New(step, expansion(), false)
	cur.Move(4) // the last line of the expanded file

	cur.Move(1)

	if row := cur.Current(); row.Kind != cursor.Stop || row.Ack != 1 {
		t.Errorf("expected the cursor to pass the binary and land on the next stop, got %+v", row)
	}
}

func TestASelectionInAcknowledgedCodeNamesTheAcknowledgement(t *testing.T) {
	cur := cursor.New(acknowledged(), expansion(), false)
	cur.Move(2) // the removed row of the expanded file

	cur.Extend(1)

	run, ok := cur.Selection()
	if !ok {
		t.Fatal("expected acknowledged code to be selectable")
	}
	if run.Ack != 0 || run.Excerpt != 0 || run.Start != (cursor.RowRef{Side: "old", Line: 2}) || run.End != (cursor.RowRef{Side: "new", Line: 2}) {
		t.Errorf("unexpected run %+v", run)
	}
}

func TestAStopCannotBeSelected(t *testing.T) {
	cur := cursor.New(acknowledged(), nil, false)
	cur.Move(1) // the stop

	if _, ok := cur.Selection(); ok {
		t.Error("a stop is not code and cannot be anchored")
	}
}

func TestExpandingAnAcknowledgementLandsOnItsFirstLineOfCode(t *testing.T) {
	cur := cursor.New(acknowledged(), expansion(), false)

	cur.EnterAcknowledgement(0)

	if row := cur.Current(); row.Kind != cursor.Code || row.Ack != 0 || row.Number != 2 || row.Side != "old" {
		t.Errorf("expected the cursor on the expansion's first line, got %+v", row)
	}
}

func TestTheCursorDoesNotOpenOnASignpost(t *testing.T) {
	cur := cursor.New(signposted(), nil, false)

	if !cur.OnCode() {
		t.Errorf("expected the cursor to open on code, got kind %v", cur.Current().Kind)
	}
	if got := cur.Current().Number; got != 4 {
		t.Errorf("expected the cursor on the first code row, got line %d", got)
	}
}

func TestTheCursorPassesOverASignpostGoingBack(t *testing.T) {
	cur := cursor.New(signposted(), nil, false)
	cur.Move(1) // onto code line 5

	cur.Move(-1)
	cur.Move(-1)

	if !cur.OnCode() {
		t.Errorf("expected the cursor to stay on code, got kind %v", cur.Current().Kind)
	}
}
