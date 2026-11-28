package tui

import (
	"maps"
	"slices"

	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// dbn holds one cursor for each review, with the reading aids that change
// where it can stop (expanded Acknowledgements and the source view), and every
// window open on the review follows them: whichever window moved last leads.
// The window moves its own cursor as the Reviewer presses keys and reports
// where it landed; a poll then brings it any move made since in another
// window, which it follows. Wrap stays the window's own, since it changes only
// how the pane is drawn.

// cursorPlace is where the cursor is in the review it is on: as the page finds
// it, and as another window finds it among its own rows, the row it rests on
// with, while selecting, the row the selection began at.
type cursorPlace struct {
	review    string
	cursor    daemon.CursorWire
	at        daemon.SpotWire
	anchor    daemon.SpotWire
	selecting bool
}

// wire is the cursor as dbn holds it.
func (p cursorPlace) wire() daemon.ReviewCursorWire {
	at := p.at
	held := daemon.ReviewCursorWire{CursorWire: p.cursor, At: &at}
	if p.selecting {
		anchor := p.anchor
		held.Anchor = &anchor
	}
	return held
}

// cursorAt is where the cursor is, or false off a Step. The page draws each
// Document rendered, so in a Document the cursor is its block, even where the
// pane shows the Document as source; in code, and on a line of a Document's
// code block, it is the line. A code block's fence, which the page does not
// draw, is the block. Anywhere the page does not draw, an Acknowledgement, is
// in no Excerpt.
func (m model) cursorAt() (cursorPlace, bool) {
	if !m.inStep() || len(m.cursor.Rows()) == 0 {
		return cursorPlace{}, false
	}
	line := m.cursor.Current()
	at := daemon.CursorWire{Step: m.view.Position, Excerpt: -1}
	switch {
	case line.Ack >= 0 || line.Excerpt < 0:
	case line.CodeLine && !fence.MatchString(line.Text):
		at.Excerpt, at.Side, at.Line = line.Excerpt, line.Side, line.Number
	case line.Block > 0:
		at.Excerpt, at.Block = line.Excerpt, line.Block
	case m.cursor.Source() && line.InBlock > 0:
		at.Excerpt, at.Block = line.Excerpt, line.InBlock
	default:
		at.Excerpt, at.Side, at.Line = line.Excerpt, line.Side, line.Number
	}
	place := cursorPlace{review: m.client.review, cursor: at, at: daemon.SpotOf(line)}
	if anchor, ok := m.cursor.Anchor(); ok {
		place.anchor, place.selecting = daemon.SpotOf(anchor), true
	}
	return place, true
}

// reportCursor tells dbn where the cursor is, for the review's page and every
// other window to follow: when it is somewhere other than before, or, with no
// before, wherever it is. The window has then heard of every move up to its
// own.
func (m model) reportCursor(before *cursorPlace) model {
	if m.cursorReport == nil {
		return m
	}
	at, ok := m.cursorAt()
	if !ok || (before != nil && at == *before) {
		return m
	}
	m.moves = max(m.moves, m.cursorReport(at.review, at.wire()))
	return m
}

// readingPlace is the reading aids the window shows on the Step in view.
type readingPlace struct {
	review string
	step   int
	// expanded is the Acknowledgements expanded, by index, in order.
	expanded []int
	source   bool
}

func (p readingPlace) same(other readingPlace) bool {
	return p.review == other.review && p.step == other.step && p.source == other.source &&
		slices.Equal(p.expanded, other.expanded)
}

// readingAt is the reading aids the window shows, or false off a Step.
func (m model) readingAt() (readingPlace, bool) {
	if !m.inStep() {
		return readingPlace{}, false
	}
	return readingPlace{
		review: m.client.review, step: m.view.Position,
		expanded: slices.Sorted(maps.Keys(m.expanded)), source: m.showSource,
	}, true
}

// reportReading tells dbn the reading aids the window shows, for every other
// window to follow, as reportCursor does the cursor.
func (m model) reportReading(before *readingPlace) model {
	if m.readingReport == nil {
		return m
	}
	reading, ok := m.readingAt()
	if !ok || (before != nil && reading.same(*before)) {
		return m
	}
	wire := daemon.ReadingWire{Step: reading.step, Expanded: reading.expanded, Source: reading.source}
	m.moves = max(m.moves, m.readingReport(reading.review, wire))
	return m
}

// follow catches the window up to the review's cursor and reading aids, when
// the view in hand has news of them: a move made in another window since this
// one last heard. A view counting no more moves than the window has heard of
// is no news, even where it differs from the window, since it may have been
// read before the window's own latest move reached dbn.
func (m *model) follow() {
	view := m.view
	if view == nil || view.Moves <= m.moves {
		return
	}
	m.moves = view.Moves
	if !m.inStep() {
		return
	}
	if reading := view.Reading; reading != nil && reading.Step == view.Position {
		m.followReading(*reading)
	}
	if held := view.Cursor; held != nil && held.At != nil && held.Step == view.Position {
		m.followCursor(*held)
	}
}

// followReading shows the reading aids another window set: the same
// Acknowledgements expanded, fetching any this window has not, and the same
// view of each Document. The cursor stays on the row it was on, or its
// counterpart, until the cursor itself is followed.
func (m *model) followReading(reading daemon.ReadingWire) {
	expanded := map[int][]daemon.ExcerptWire{}
	for _, k := range reading.Expanded {
		if views, ok := m.expanded[k]; ok {
			expanded[k] = views
			continue
		}
		if k >= len(m.view.Step.Acknowledgements) {
			continue
		}
		if views, ok := m.client.expand(m.view.Position, k); ok {
			expanded[k] = views
		}
	}
	if reading.Source == m.showSource && slices.Equal(slices.Sorted(maps.Keys(expanded)), slices.Sorted(maps.Keys(m.expanded))) {
		return
	}
	if len(expanded) == 0 {
		expanded = nil
	}
	m.expanded, m.showSource = expanded, reading.Source
	if len(m.cursor.Rows()) == 0 {
		m.syncCursor()
		return
	}
	m.relayout(m.cursor.Current())
}

// followCursor puts the cursor where another window left it, with the
// selection it was making, or none: a move made elsewhere clears a selection
// in progress here.
func (m *model) followCursor(held daemon.ReviewCursorWire) {
	if len(m.cursor.Rows()) == 0 {
		return
	}
	if here, ok := m.cursorAt(); ok && here.at == *held.At &&
		here.selecting == (held.Anchor != nil) && (held.Anchor == nil || here.anchor == *held.Anchor) {
		return
	}
	was := m.cursor.At()
	m.cursor.ClearSelection()
	// A selection begun on a row this window cannot find is not made at all,
	// rather than begun somewhere else.
	if held.Anchor != nil {
		m.cursor.Restore(held.Anchor.Row())
		if m.cursor.Current().SameSpot(held.Anchor.Row()) {
			m.cursor.ToggleSelect()
		}
	}
	m.cursor.Restore(held.At.Row())
	m.cursor.moved(was)
}
