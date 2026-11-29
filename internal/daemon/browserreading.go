package daemon

import (
	"slices"

	"github.com/probertson/diff-by-numbers/internal/cursor"
	"github.com/probertson/diff-by-numbers/internal/review"
)

// The reading aids, taken from the page. Expanding an Acknowledgement (x) and
// the source view (s) change where the cursor can stop, so dbn holds them for
// every window (heldcursor.go); taking either from the page lays the review's
// cursor out again over what they then show, as the TUI does over its own.
// What the Round is compared with is the review's already, and switching it
// lays the cursor out again too. Wrap (w) is each window's own, so dbn only
// tells the page to switch it.

// readingAids are the reading aids dbn holds for the Step in view, with the
// Excerpts of each Acknowledgement they expand, by index.
type readingAids struct {
	ReadingWire
	expanded map[int][]ExcerptWire
}

// heldReading is the reading aids dbn holds for the Step in view: the source
// view as the review last had it, on whichever Step, since it holds for the
// whole review as the TUI's does; and the Acknowledgements expanded on this
// Step, none before any window has expanded one on it. An Acknowledgement
// whose code can no longer be fetched is left collapsed. It is called under
// the lock.
func (d *Daemon) heldReading(session *review.Session, view ViewWire) readingAids {
	aids := readingAids{ReadingWire: ReadingWire{Step: view.Position}, expanded: map[int][]ExcerptWire{}}
	held := d.places.get(session.ReviewID()).reading
	if held == nil {
		return aids
	}
	aids.Source = held.Source
	if held.Step != view.Position {
		return aids
	}
	for _, k := range held.Expanded {
		views, err := session.ExpandAcknowledgement(view.Position, k)
		if err != nil {
			continue
		}
		aids.Expanded = append(aids.Expanded, k)
		aids.expanded[k] = toExcerptWires(views)
	}
	return aids
}

// layOut is a cursor over the Step in view as the reading aids show it, where
// a Step starts it.
func layOut(view ViewWire, aids readingAids) cursor.Cursor {
	expanded := map[int][]cursor.Excerpt{}
	for k, excerpts := range aids.expanded {
		expanded[k] = []cursor.Excerpt{}
		for _, excerpt := range excerpts {
			expanded[k] = append(expanded[k], excerpt.CursorExcerpt())
		}
	}
	return cursor.New(view.Step.CursorStep(), expanded, aids.Source)
}

// showsDocument reports whether a Step's pane draws any Document, in its own
// Excerpts or an expanded Acknowledgement's: the only places s changes. Only
// a Document's rows are in a block, formatted or shown as source.
func showsDocument(c cursor.Cursor) bool {
	return slices.ContainsFunc(c.Rows(), func(row cursor.Row) bool { return row.Block > 0 || row.InBlock > 0 })
}

// changeReading changes the reading aids of the Step in view as change says,
// and lays the review's cursor out again over what they then show. change is
// handed the aids to change and the cursor as it is, and answers where the
// cursor lands once they have changed or, with nothing changed, what to tell
// the Reviewer instead. dbn holds the aids and the cursor for every window to
// follow, and redraws the review's pages.
func (d *Daemon) changeReading(session *review.Session, change func(aids *readingAids, c cursor.Cursor) (land func(*cursor.Cursor), status string)) (ActedWire, error) {
	var acted ActedWire
	var reading ReadingWire
	var now *ReviewCursorWire
	changed := false
	_ = d.locked(func() error {
		view := toViewWire(session.View())
		if view.Step == nil {
			return nil
		}
		c, _ := d.heldCursor(session, view)
		aids := d.heldReading(session, view)
		land, status := change(&aids, c)
		if land == nil {
			acted.Status = status
			return nil
		}
		for _, k := range aids.Expanded {
			if _, ok := aids.expanded[k]; ok {
				continue
			}
			views, err := session.ExpandAcknowledgement(view.Position, k)
			if err != nil {
				acted.Status = "could not fetch the acknowledged code"
				return nil
			}
			aids.expanded[k] = toExcerptWires(views)
		}
		for k := range aids.expanded {
			if !slices.Contains(aids.Expanded, k) {
				delete(aids.expanded, k)
			}
		}
		next := layOut(view, aids)
		land(&next)
		if held, ok := HeldCursorOf(view.Position, next); ok {
			now = &held
		}
		reading, changed = aids.ReadingWire, true
		return nil
	})
	if !changed {
		return acted, nil
	}
	d.places.move(session.ReviewID(), func(place *pagePlace) { place.reading, place.cursor = &reading, now })
	d.changed(session.ReviewID())
	return acted, nil
}

// expandHere expands the Acknowledgement the cursor is in, on its stop or in
// its expanded code, or collapses it, as the TUI's x does: expanding lands on
// the first line of its code, if it has any, and collapsing returns to its
// stop.
func expandHere(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	return d.changeReading(session, func(aids *readingAids, c cursor.Cursor) (func(*cursor.Cursor), string) {
		if !slices.ContainsFunc(c.Rows(), func(row cursor.Row) bool { return row.Kind == cursor.Stop }) {
			return nil, "nothing to expand on this Step"
		}
		k := c.Current().Ack
		if k < 0 {
			return nil, "move down to an Acknowledgement to expand it"
		}
		stop := cursor.Row{Kind: cursor.Stop, Ack: k, Excerpt: -1}
		if c.IsExpanded(k) {
			aids.Expanded = slices.DeleteFunc(aids.Expanded, func(expanded int) bool { return expanded == k })
			return func(c *cursor.Cursor) { c.Restore(stop) }, ""
		}
		aids.Expanded = append(aids.Expanded, k)
		return func(c *cursor.Cursor) {
			c.Restore(stop)
			c.EnterAcknowledgement(k)
		}, ""
	})
}

// switchSource switches every Document between formatted and source, as the
// TUI's s does, the cursor kept on the same text: a block on its first line,
// and a line on the block it lies in.
func switchSource(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	return d.changeReading(session, func(aids *readingAids, c cursor.Cursor) (func(*cursor.Cursor), string) {
		if !showsDocument(c) {
			return nil, "no Document on this Step to show as source"
		}
		aids.Source = !aids.Source
		spot := c.Current()
		return func(c *cursor.Cursor) { c.Restore(spot) }, ""
	})
}

// switchComparison switches what a Revision Round's code is shaded against,
// the previous round or everything under review, as the TUI's b does. The
// Step in view is drawn from other rows then, so the review's cursor is laid
// out again over them, on the same row where it is still there. A first
// round has nothing to compare with, so nothing happens.
func switchComparison(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	var now *ReviewCursorWire
	switched, moved := false, false
	err := d.locked(func() error {
		view := toViewWire(session.View())
		if view.PreviousRound == 0 {
			return nil
		}
		c, onStep := d.heldCursor(session, view)
		if err := session.ToggleSincePreviousRound(); err != nil {
			return err
		}
		switched = true
		if !onStep {
			return nil
		}
		view = toViewWire(session.View())
		next := layOut(view, d.heldReading(session, view))
		next.Restore(c.Current())
		if held, ok := HeldCursorOf(view.Position, next); ok {
			now = &held
		}
		moved = true
		return nil
	})
	if err != nil || !switched {
		return ActedWire{}, err
	}
	if moved {
		d.places.move(session.ReviewID(), func(place *pagePlace) { place.cursor = now })
	}
	d.changed(session.ReviewID())
	return ActedWire{}, nil
}

// wrapLines has the page switch whether its code lines wrap, which changes
// nothing dbn holds: wrapping changes only how a window draws, never where
// the cursor can stop.
func wrapLines(*Daemon, *review.Session, ActionWire) (ActedWire, error) {
	return ActedWire{Wrap: true}, nil
}
