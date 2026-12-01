package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/probertson/diff-by-numbers/internal/cursor"
	"github.com/probertson/diff-by-numbers/internal/review"
)

// dbn holds one cursor for each review, with the reading aids that change
// where it can stop, and every window follows them: whichever window moved
// last leads (#200). A window moves its own cursor by the rules in
// internal/cursor and reports where it landed; every other window reads the
// review's cursor from the view it polls, and finds the same rows among its own
// by what they are (SpotWire). Wrap is not held here: it changes only how a
// window draws, never where the cursor can stop, so each window keeps its own.

// ReviewCursorWire is the review's cursor: as a window reports it each time
// its cursor moves, and as dbn holds it and hands it to each window that polls.
//
// CursorWire is where the page draws it. At is the row of the Step's pane it
// rests on and Anchor, while a selection is in progress, the row the selection
// began at. A report without At says only where the page draws the cursor,
// which no window can follow.
type ReviewCursorWire struct {
	CursorWire
	At     *SpotWire `json:"at,omitempty"`
	Anchor *SpotWire `json:"anchor,omitempty"`
}

func (c *ReviewCursorWire) check() error {
	if err := c.CursorWire.check(); err != nil {
		return err
	}
	if c.Anchor != nil && c.At == nil {
		return errors.New("a selection ends where the cursor rests, so it needs one")
	}
	for _, spot := range []*SpotWire{c.At, c.Anchor} {
		if spot == nil {
			continue
		}
		if err := spot.check(); err != nil {
			return err
		}
	}
	return nil
}

// SpotWire names a row of a Step's pane by what it is (cursor.Row.SameSpot)
// rather than where it is laid out: expanding an Acknowledgement shifts every
// row after it, but not what a row is. Kind is the kind of row, by its name
// in spotKinds; Acknowledgement is the Acknowledgement whose stop or expansion
// it is in, or -1 for the Step's own Excerpts; Excerpt indexes the Step's
// Excerpts or that expansion's, and is -1 on a stop.
type SpotWire struct {
	Kind            string `json:"kind"`
	Acknowledgement int    `json:"acknowledgement"`
	Excerpt         int    `json:"excerpt"`
	Side            string `json:"side,omitempty"`
	Line            int    `json:"line,omitempty"`
}

// spotKinds names each kind of row on the wire.
var spotKinds = map[cursor.Kind]string{
	cursor.Code: "code", cursor.Stop: "stop", cursor.Note: "note", cursor.Signpost: "signpost", cursor.Fence: "fence",
}

// SpotOf names a row of a Step's pane.
func SpotOf(row cursor.Row) SpotWire {
	return SpotWire{Kind: spotKinds[row.Kind], Acknowledgement: row.Ack, Excerpt: row.Excerpt, Side: row.Side, Line: row.Number}
}

// Row is the row a SpotWire names, as a cursor is restored to it
// (cursor.Cursor.Restore).
func (s SpotWire) Row() cursor.Row {
	row := cursor.Row{Ack: s.Acknowledgement, Excerpt: s.Excerpt, Side: s.Side, Number: s.Line}
	for kind, name := range spotKinds {
		if name == s.Kind {
			row.Kind = kind
		}
	}
	return row
}

func (s *SpotWire) check() error {
	for _, name := range spotKinds {
		if name == s.Kind {
			return nil
		}
	}
	return fmt.Errorf("no kind of row %q", s.Kind)
}

// ReadingWire is the review's reading aids that change where the cursor can
// stop: the Acknowledgements of Step expanded (x), by index, and whether every
// Document is shown as its source (s), which holds on every Step, not only
// Step. A window reports them each time they change, and dbn holds them for
// every window.
type ReadingWire struct {
	Step     int   `json:"step"`
	Expanded []int `json:"expanded,omitempty"`
	Source   bool  `json:"source,omitempty"`
}

func (r *ReadingWire) check() error {
	if r.Step < 1 {
		return errors.New("reading aids are a Step's, numbered from 1")
	}
	for _, k := range r.Expanded {
		if k < 0 {
			return fmt.Errorf("no Acknowledgement %d", k)
		}
	}
	return nil
}

// MovesWire is dbn's answer to a report of the cursor or the reading aids: how
// many changes to either the review has had, this one included, which the view
// carries too (ViewWire.Moves). A window knows a view counting no more than
// the changes it has heard of has nothing new to follow, and that a view read
// before its own latest report is behind it.
type MovesWire struct {
	Moves int `json:"moves"`
}

// reportCursor takes a window's report of where its cursor is on a review,
// which is now the review's cursor, and tells the review's pages where it
// moved to.
func (d *Daemon) reportCursor(session *review.Session, w http.ResponseWriter, r *http.Request) {
	var report ReviewCursorWire
	if !readReport(w, r, "cursor", &report) {
		return
	}
	d.acting.Lock()
	defer d.acting.Unlock()
	moves := d.places.move(session.ReviewID(), func(place *pagePlace) { place.cursor = &report })
	var lit []string
	_ = d.locked(func() error {
		view := toViewWire(session.View())
		if held, ok := d.heldCursor(session, view); ok {
			lit = litPlaces(view.Position, held)
		}
		return nil
	})
	d.pages.publish(session.ReviewID(), cursorEvent(report.CursorWire, lit))
	answerMoves(w, moves)
}

// reportReading takes a window's report of the reading aids it shows on a
// review, which are now the review's.
func (d *Daemon) reportReading(session *review.Session, w http.ResponseWriter, r *http.Request) {
	var report ReadingWire
	if !readReport(w, r, "reading", &report) {
		return
	}
	d.acting.Lock()
	defer d.acting.Unlock()
	moves := d.places.move(session.ReviewID(), func(place *pagePlace) { place.reading = &report })
	answerMoves(w, moves)
}

func answerMoves(w http.ResponseWriter, moves int) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(MovesWire{Moves: moves})
}

// putHeld puts on a review's view the cursor, reading aids and shared screen
// dbn holds for it, for the window polling it to follow, and the windows with a
// draft open.
func (d *Daemon) putHeld(view *ViewWire, reviewID string) {
	place := d.places.get(reviewID)
	view.Cursor, view.Reading, view.Moves = place.cursor, place.reading, place.moves
	view.Screen = place.sharedScreen()
	view.Drafts = d.windows.drafts(reviewID)
}

// pagedAt is where on the page of Step position a row of its pane is drawn,
// as HeldCursorOf says of the cursor's row.
func pagedAt(position int, line cursor.Row) CursorWire {
	at := CursorWire{Step: position, Excerpt: -1}
	if line.Ack >= 0 && (line.Excerpt >= 0 || line.Kind == cursor.Stop) {
		at.Acknowledgement = line.Ack + 1
	}
	switch {
	case line.Excerpt < 0:
	case line.CodeLine && !fenceLine.MatchString(line.Text):
		at.Excerpt, at.Side, at.Line = line.Excerpt, line.Side, line.Number
	case line.Block > 0:
		at.Excerpt, at.Block = line.Excerpt, line.Block
	default:
		at.Excerpt, at.Side, at.Line = line.Excerpt, line.Side, line.Number
	}
	return at
}

// HeldCursorOf is a cursor over the pane of Step position as dbn holds it, or
// false where the Step has nowhere for it to stop. The page draws each
// Document as the pane does, so in a Document formatted the cursor is its
// block, and in one shown as source its line; in code, and on a line of a
// Document's code block, it is the line. A code block's fence, which the page
// does not draw, is the block. An Acknowledgement's stop, which the page draws
// as its heading, is in no Excerpt; its expanded code is drawn as the Step's
// own is.
func HeldCursorOf(position int, c cursor.Cursor) (ReviewCursorWire, bool) {
	if len(c.Rows()) == 0 {
		return ReviewCursorWire{}, false
	}
	line := c.Current()
	at := pagedAt(position, line)
	spot := SpotOf(line)
	held := ReviewCursorWire{CursorWire: at, At: &spot}
	if anchor, ok := c.Anchor(); ok {
		begun := SpotOf(anchor)
		held.Anchor = &begun
	}
	return held, true
}
