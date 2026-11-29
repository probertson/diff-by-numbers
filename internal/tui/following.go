package tui

import (
	"maps"
	"slices"

	"github.com/probertson/diff-by-numbers/internal/cursor"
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

// cursorAt is where the cursor is, or false off a Step (daemon.HeldCursorOf).
func (m model) cursorAt() (cursorPlace, bool) {
	if !m.inStep() {
		return cursorPlace{}, false
	}
	held, ok := daemon.HeldCursorOf(m.view.Position, m.cursor.Cursor)
	if !ok {
		return cursorPlace{}, false
	}
	place := cursorPlace{review: m.client.review, cursor: held.CursorWire, at: *held.At}
	if held.Anchor != nil {
		place.anchor, place.selecting = *held.Anchor, true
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
	m.followScreen(*view)
	if !m.inStep() {
		return
	}
	if reading := view.Reading; reading != nil {
		m.followReading(*reading, reading.Step == view.Position)
	}
	if held := view.Cursor; held != nil && held.At != nil && held.Step == view.Position {
		m.followCursor(*held)
	}
}

// followScreen shows the screen every window shows, as another window left
// it: the Comment List, narrowed and with its cursor where that window left
// them, or, once it is left, the screen it was opened from; the Hand Off check
// and, once it is left, where it was opened from; the conclusion screen and
// back; and the review again once it is resumed. An armed y/n was asked of a
// list that has changed under it, so it is let go. A window on a screen of
// its own (a choice of question) stays there, as one writing a note holds
// still.
func (m *model) followScreen(view daemon.ViewWire) {
	shown := daemon.ScreenReview
	if view.Screen != nil {
		shown = view.Screen.Screen
	}
	switch {
	case shown == daemon.ScreenList && view.Screen.List != nil:
		list := *view.Screen.List
		if m.mode != modeList {
			m.status = "" // the list has no status row, as openList says
			m.mode = modeList
		}
		m.listReturn = modeReview
		if list.From == daemon.ScreenConclusion {
			m.listReturn = modeConclusion
		}
		m.commentFilter = commentFilter{}
		if only := list.Only; only != nil {
			m.commentFilter = commentFilter{active: true, repository: only.Repository, file: only.File}
			for _, row := range only.Rows {
				m.commentFilter.rows = append(m.commentFilter.rows, cursor.RowRef{Side: row.Side, Line: row.Line})
			}
		}
		m.commentCursor = list.At
		m.clampCommentCursor(len(m.filteredComments()))
		m.confirmingDelete = false
	case m.mode == modeList:
		m.commentFilter = commentFilter{}
		m.confirmingDelete = false
		m.mode = m.listReturn
	case m.mode == modeDone:
		if !view.Finished && !view.Concluded {
			m.mode = modeReview
		}
	case shown == daemon.ScreenHandOffCheck:
		if m.mode == modeReview || m.mode == modeConclusion {
			m.handOffReturn = m.mode
			m.questionCursor = 0
			m.mode = modeUnanswered
		}
	case m.mode == modeUnanswered:
		m.mode = modeReview
		if shown == daemon.ScreenConclusion {
			m.mode = modeConclusion
		}
	case shown == daemon.ScreenConclusion:
		if m.mode == modeReview && m.inStep() && view.Position == view.StepCount {
			m.mode = modeConclusion
		}
	case m.mode == modeConclusion:
		m.mode = modeReview
	}
}

// followReading shows the reading aids another window set: the same view of
// each Document, which holds for the whole review, and, where they were set
// on this Step (onStep), the same Acknowledgements expanded, fetching any this
// window has not. The cursor stays on the row it was on, or its counterpart,
// until the cursor itself is followed.
func (m *model) followReading(reading daemon.ReadingWire, onStep bool) {
	if !onStep {
		reading.Expanded = slices.Sorted(maps.Keys(m.expanded))
	}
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
