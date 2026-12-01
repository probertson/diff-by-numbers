package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/probertson/diff-by-numbers/internal/cursor"
	"github.com/probertson/diff-by-numbers/internal/present"
	"github.com/probertson/diff-by-numbers/internal/review"
)

// The Browser App acts by naming an action from present's list, which dbn
// takes for it on the review's cursor and tells every window of (#204). The
// page never decides what an action means: it forwards the keys and clicks the
// stop it was drawn with says it takes (pageKeys), and follows the change
// stream like any window. Each action is taken through act alone, so another
// way of reaching dbn than the page's POST could take the same actions.

// ActionWire is an action the page asks dbn to take: an action's ID from
// present's list, and the key that named it, which an action taken by several
// keys (a Chapter's digit) reads. Page is the id dbn gave the page, which an
// action of its composer needs, Text what the page's text box holds, which
// saving it sends, and Place, for a Comment from the hover button, the place
// on the page (data-place) of the one block or line it is on.
type ActionWire struct {
	Action present.ActionID `json:"action"`
	Key    string           `json:"key,omitempty"`
	Page   string           `json:"page,omitempty"`
	Text   string           `json:"text,omitempty"`
	Place  string           `json:"place,omitempty"`
}

// ActedWire is dbn's answer to an action it took: what to tell the Reviewer,
// if anything, text for the page to copy, if the action copies some, and
// whether the page's composer is open once it is taken, which the page holds
// still for.
type ActedWire struct {
	Status string `json:"status,omitempty"`
	Copy   string `json:"copy,omitempty"`
	Draft  bool   `json:"draft,omitempty"`
	// Wrap is the page to switch whether its code lines wrap. Wrap is each
	// window's own (#204), so dbn holds nothing of it and only says so.
	Wrap bool `json:"wrap,omitempty"`
}

// errNotHere is an action the page cannot take where the Reviewer is.
var errNotHere = errors.New("not taken here")

// pageHandler is how dbn takes an action for the page.
type pageHandler func(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error)

// pageHandlers is how dbn takes each action the page offers.
var pageHandlers = map[present.ActionID]pageHandler{
	present.Continue: advanceStop,
	present.Advance:  advanceStop,
	present.Back:     stopMove((*review.Session).Back),
	present.Overview: toOverview,
	present.Chapter: func(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
		if len(action.Key) != 1 || action.Key[0] < '1' || action.Key[0] > '9' {
			return ActedWire{}, fmt.Errorf("%w: a Chapter is gone to by its digit", errNotHere)
		}
		return stopMove(func(s *review.Session) error { return s.GoToChapter(int(action.Key[0] - '0')) })(d, session, action)
	},

	present.Up:   orCheck(-1, orChoice(-1, cursorMove(func(c *cursor.Cursor) string { return blockedStatus(c.Move(-1)) }))),
	present.Down: orCheck(1, orChoice(1, cursorMove(func(c *cursor.Cursor) string { return blockedStatus(c.Move(1)) }))),
	present.ExtendUp: onCode(func(c *cursor.Cursor) string {
		return blockedStatus(c.Extend(-1))
	}),
	present.ExtendDown: onCode(func(c *cursor.Cursor) string {
		return blockedStatus(c.Extend(1))
	}),
	present.Select: onCode(func(c *cursor.Cursor) string {
		c.ToggleSelect()
		return ""
	}),
	present.StopSelecting: cursorMove(func(c *cursor.Cursor) string {
		c.ClearSelection()
		return ""
	}),
	present.Copy: copyAnchor,

	present.Comment: onPage(commentAt),
	present.Edit:    onPage(openEdit),
	present.Answer:  onPage(openAnswer),
	present.Save:    onPage(saveDraft),
	present.Delete:  onPage(deleteDraft),
	present.Cancel:  onPage(cancelDraft),
	// The text box adds a line itself, so there is nothing for dbn to do.
	present.NewLine: func(*Daemon, *review.Session, ActionWire) (ActedWire, error) { return ActedWire{Draft: true}, nil },

	present.AnswerChosen:    onPage(answerChosen),
	present.WithdrawCarried: onPage(withdrawCarried),
	present.CloseQuestions:  onPage(closeChoice),
	present.Confirm:         onPage(confirm),
	present.Decline:         onPage(decline),

	present.List:           openList,
	present.EditListed:     onPage(editListed),
	present.WithdrawListed: onPage(askWithdrawListed),
	present.CloseList:      closeList,

	present.ReRaise:       onPage(openReRaise),
	present.ReRaiseChosen: onPage(reRaiseChosen),
	present.CloseReRaise:  onPage(closeReRaise),

	present.Expand:  expandHere,
	present.Source:  switchSource,
	present.Compare: switchComparison,
	present.Wrap:    wrapLines,

	present.HandOff:         handOff,
	present.GoToQuestion:    goToChecked,
	present.HandOffAnyway:   handOffAnyway,
	present.CloseCheck:      closeCheck,
	present.LeaveConclusion: leaveConclusion,
	present.Resume:          resume,
	// The page goes into a Revision Round as it arrives, rather than holding
	// on the handed-off screen until told to, so there is nothing to do.
	present.ReviewRevision: func(*Daemon, *review.Session, ActionWire) (ActedWire, error) { return ActedWire{}, nil },
}

// pageScreens are the screens the page acts on.
var pageScreens = []present.Screen{
	present.ScreenWaiting, present.ScreenOverview, present.ScreenIntro, present.ScreenStep,
	present.ScreenConclusion, present.ScreenNote, present.ScreenHandOffCheck, present.ScreenQuestions,
	present.ScreenList, present.ScreenReRaise, present.ScreenDone, present.ScreenConfirm,
}

// pageOffers reports whether the page offers an action: any that is not the
// TUI's alone.
func pageOffers(id present.ActionID) bool {
	action, ok := actionByID(id)
	return ok && !action.TUIOnly
}

func actionByID(id present.ActionID) (present.Action, bool) {
	i := slices.IndexFunc(present.Actions, func(a present.Action) bool { return a.ID == id })
	if i < 0 {
		return present.Action{}, false
	}
	return present.Actions[i], true
}

// act takes an action for the page on a review: one the page offers, on the
// screen the Reviewer is on, which no other action or report changes until it
// is taken.
func (d *Daemon) act(session *review.Session, action ActionWire) (ActedWire, error) {
	d.acting.Lock()
	defer d.acting.Unlock()
	listed, ok := actionByID(action.Action)
	if !ok || !pageOffers(action.Action) {
		return ActedWire{}, fmt.Errorf("%w: the page takes no action %q", errNotHere, action.Action)
	}
	screen, ok := d.pageScreen(session, action.Page)
	switch {
	case screen != present.ScreenNote && slices.Equal(listed.Screens, []present.Screen{present.ScreenNote}):
		// The page's composer, which dbn closed while the page held still.
		return ActedWire{}, errNoComposer
	case !ok || !offeredHere(listed, screen):
		return ActedWire{}, fmt.Errorf("%w: %q is not taken on this screen", errNotHere, action.Action)
	}
	return pageHandlers[action.Action](d, session, action)
}

// maxActionBytes is the most of an action the action route reads: far more
// than any Comment's text, and little enough that no page can have dbn hold
// much.
const maxActionBytes = 1 << 20

// serveAction is the page's action route: it reads the action, has act take
// it, and answers what act says. An action of a composer dbn has closed is
// answered as gone, which the page takes to let go of its draft.
func (d *Daemon) serveAction(session *review.Session, w http.ResponseWriter, r *http.Request) {
	var action ActionWire
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxActionBytes)).Decode(&action); err != nil {
		status := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, "bad action: "+err.Error(), status)
		return
	}
	acted, err := d.act(session, action)
	switch {
	case errors.Is(err, errNoComposer):
		http.Error(w, err.Error(), http.StatusGone)
		return
	case errors.Is(err, errNotHere):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(acted)
}

// pageScreen is which of present's screens a page shows for a review, or
// false at the Inbox, where it shows none: a y/n while it asks one, over its
// composer too, a note being written while its composer is open, the choice
// of a question or of a resolution to re-raise while it is choosing one, and
// otherwise the screen every window shows.
func (d *Daemon) pageScreen(session *review.Session, page string) (present.Screen, bool) {
	if held, ok := d.windows.page(session.ReviewID(), page); ok {
		switch {
		case held.confirming != nil:
			return present.ScreenConfirm, true
		case held.composer != nil:
			return present.ScreenNote, true
		}
	}
	if _, _, ok := d.choice(session, page); ok {
		return present.ScreenQuestions, true
	}
	if _, _, ok := d.reRaiseOffer(session, page); ok {
		return present.ScreenReRaise, true
	}
	var view ViewWire
	_ = d.locked(func() error {
		view = toViewWire(session.View())
		return nil
	})
	return screenOf(view, d.places.get(session.ReviewID()).screen)
}

func screenOf(view ViewWire, screen Screen) (present.Screen, bool) {
	switch {
	case screen == ScreenInbox:
		return 0, false
	case view.Finished:
		return present.ScreenDone, true
	case screen == ScreenConclusion:
		return present.ScreenConclusion, true
	case screen == ScreenList:
		return present.ScreenList, true
	case screen == ScreenHandOffCheck:
		return present.ScreenHandOffCheck, true
	case !view.Posted:
		return present.ScreenWaiting, true
	case view.Step != nil:
		return present.ScreenStep, true
	case view.ChapterIntro > 0:
		return present.ScreenIntro, true
	}
	return present.ScreenOverview, true
}

// stopMove is an action that moves the review to another stop, which every
// window follows.
func stopMove(move func(*review.Session) error) pageHandler {
	return func(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
		if err := d.locked(func() error { return move(session) }); err != nil {
			return ActedWire{}, err
		}
		d.changed(session.ReviewID())
		return ActedWire{}, nil
	}
}

// cursorMove is an action that moves the review's cursor over the Step in
// view, by the rules both surfaces run (package cursor), and answers what the
// move tells the Reviewer. Off a Step, the arrows are the browser's to scroll
// with, so nothing moves.
func cursorMove(move func(c *cursor.Cursor) (status string)) pageHandler {
	return func(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
		var acted ActedWire
		err := d.moveCursor(session, func(c *cursor.Cursor, _ *review.Session) error {
			acted.Status = move(c)
			return nil
		})
		return acted, err
	}
}

// onCode is a move of the cursor only a line of code or a block of a Document
// can make: not an Acknowledgement's stop.
func onCode(move func(c *cursor.Cursor) (status string)) pageHandler {
	return cursorMove(func(c *cursor.Cursor) string {
		if !c.OnCode() {
			return noCodeStatus(*c)
		}
		return move(c)
	})
}

// copyAnchor composes the Anchor of the selection, or of the cursor's row, for
// the page to copy, and ends the selection, as the TUI's y does.
func copyAnchor(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	var acted ActedWire
	err := d.moveCursor(session, func(c *cursor.Cursor, session *review.Session) error {
		if !c.OnCode() {
			acted.Status = noCodeStatus(*c)
			return nil
		}
		run, ok := c.Selection()
		if !ok {
			acted.Status = present.OneExcerpt
			return nil
		}
		anchor, err := session.Anchor(anchorOf(run).target())
		if err != nil {
			return err
		}
		acted.Copy, acted.Status = anchor.Render(), present.Copied(run.Rows, run.Blocks)
		c.ClearSelection()
		return nil
	})
	return acted, err
}

// anchorOf is the request for the Anchor of a selected run.
func anchorOf(run cursor.Run) anchorRequest {
	request := anchorRequest{
		ExcerptIndex: run.Excerpt,
		Start:        endpointWire{Side: run.Start.Side, Line: run.Start.Line},
		End:          endpointWire{Side: run.End.Side, Line: run.End.Line},
		Blocks:       run.Blocks > 0,
	}
	if run.Ack >= 0 {
		ack := run.Ack
		request.AcknowledgementIndex = &ack
	}
	return request
}

func blockedStatus(blocked bool) string {
	if blocked {
		return present.OneExcerpt
	}
	return ""
}

// noCodeStatus says why there is nothing to select where the cursor is, as
// the TUI does.
func noCodeStatus(c cursor.Cursor) string {
	if len(c.Rows()) > 0 && c.Current().Kind == cursor.Stop {
		if c.IsExpanded(c.Current().Ack) {
			return "move down into the code to select it"
		}
		return "expand with x to select code"
	}
	return "no readable code on this Step"
}

// moveCursor moves the review's cursor over the Step in view and, when it has
// moved, holds it there for every window to follow and tells the review's
// pages where it went. It reads the cursor and holds where it went under the
// one lock, so no other change to it comes between. A Step with nowhere to
// stop has nothing to move.
func (d *Daemon) moveCursor(session *review.Session, move func(c *cursor.Cursor, session *review.Session) error) error {
	var was, now ReviewCursorWire
	var lit []string
	var moved bool
	err := d.locked(func() error {
		view := toViewWire(session.View())
		c, ok := d.heldCursor(session, view)
		if !ok {
			return nil
		}
		was, _ = HeldCursorOf(view.Position, c)
		if err := move(&c, session); err != nil {
			return err
		}
		now, _ = HeldCursorOf(view.Position, c)
		lit = litPlaces(view.Position, c)
		moved = !sameCursor(was, now)
		if moved {
			d.places.move(session.ReviewID(), func(place *pagePlace) { place.cursor = &now })
		}
		return nil
	})
	if err != nil || !moved {
		return err
	}
	d.pages.publish(session.ReviewID(), cursorEvent(now.CursorWire, lit))
	return nil
}

// heldCursor is the review's cursor over the Step in view: laid out with the
// reading aids dbn holds, on the row it holds with the selection it holds, or,
// before any window has moved it on this Step, where a Step starts it. It is
// false off a Step and on a Step with nowhere to stop. It is called under the
// lock.
func (d *Daemon) heldCursor(session *review.Session, view ViewWire) (cursor.Cursor, bool) {
	if view.Step == nil {
		return cursor.Cursor{}, false
	}
	place := d.places.get(session.ReviewID())
	c := layOut(view, d.heldReading(session, view))
	if len(c.Rows()) == 0 {
		return c, false
	}
	// As a window follows the cursor (the TUI's followCursor): a selection
	// begun on a row that cannot be found is not made at all.
	if held := place.cursor; held != nil && held.At != nil && held.Step == view.Position {
		if held.Anchor != nil {
			c.Restore(held.Anchor.Row())
			if c.Current().SameSpot(held.Anchor.Row()) {
				c.ToggleSelect()
			}
		}
		c.Restore(held.At.Row())
	}
	return c, true
}

// sameCursor reports whether two cursors are at the same place with the same
// selection.
func sameCursor(a, b ReviewCursorWire) bool {
	same := func(x, y *SpotWire) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	return a.CursorWire == b.CursorWire && same(a.At, b.At) && same(a.Anchor, b.Anchor)
}

// actionContext is what decides the actions the page offers on the screen it
// shows, and how the keybar labels them, as the TUI's is for its own: held is
// the review's cursor over the Step in view, where there is one, and
// commentHere whether a Comment is on the row it rests on.
func actionContext(view ViewWire, screen present.Screen, held cursor.Cursor, onStep, commentHere bool) present.Context {
	here := questionsHere(view)
	c := present.Context{
		Screen: screen, Steps: view.StepCount, Chapters: len(view.Chapters),
		PreviousRound: view.PreviousRound, SincePreviousRound: view.SincePreviousRound,
		Questions:   len(here) > 0,
		CarriedOver: slices.ContainsFunc(here, func(q QuestionWire) bool { return q.CarriedOver }),
		ReRaisable:  len(reRaisable(view)) > 0,
	}
	if screen == present.ScreenStep && onStep {
		row := held.Current()
		c.Lines = true
		c.Selecting = held.Selecting()
		c.OnCode = row.Kind == cursor.Code
		c.CommentHere = commentHere
		c.OnAcknowledgement = row.Ack >= 0
		c.Expanded = row.Ack >= 0 && held.IsExpanded(row.Ack)
		c.ShowSource = held.Source()
		c.Document = showsDocument(held)
	}
	return c
}

// offeredHere reports whether the page offers an action on a screen.
func offeredHere(action present.Action, screen present.Screen) bool {
	return pageOffers(action.ID) && slices.Contains(pageScreens, screen) && slices.Contains(action.Screens, screen)
}

// keybarData is the keybar docked under a stop: the hints of the screen's own
// row, and of the persistent row under it, as the TUI's reads, and the y/n it
// asks above them, if any, as the TUI asks it above its keybar.
type keybarData struct {
	Own, Persistent []hintData
	Prompt          string
}

// hintData is one hint of the keybar. Each part is a key that takes an action
// when clicked, or, for one action, the key with its label; Label follows the
// parts when they are several keys sharing it, as "↑/↓ move" does.
type hintData struct {
	Parts []hintPart
	Label string
}

// hintPart is a part of a hint: its text, and the action a click takes with
// the key it names, or none where a click could not say which key (a range of
// Chapters' digits).
type hintPart struct {
	Text, Action, Key string
}

// newKeybarData is the keybar of what the page offers, from present's list as
// the TUI's is: the TUI's hints less those the page does not offer.
func newKeybarData(c present.Context) *keybarData {
	own, persistent := present.Keybar(c)
	return &keybarData{Own: offeredHints(own, c.Screen), Persistent: offeredHints(persistent, c.Screen)}
}

func offeredHints(row []present.Hint, screen present.Screen) []hintData {
	var hints []hintData
	for _, hint := range row {
		var actions []present.Action
		for _, id := range hint.Actions {
			if action, ok := actionByID(id); ok && offeredHere(action, screen) {
				actions = append(actions, action)
			}
		}
		if len(actions) == 0 {
			continue
		}
		keys := strings.Split(hint.Key, "/")
		if len(actions) == 1 || len(keys) != len(actions) {
			hints = append(hints, hintData{Parts: []hintPart{clicked(actions[0], hint.Text())}})
			continue
		}
		data := hintData{Label: hint.Label}
		for i, action := range actions {
			data.Parts = append(data.Parts, clicked(action, keys[i]))
		}
		hints = append(hints, data)
	}
	return hints
}

// clicked is a part of a hint that takes an action with its first key.
func clicked(action present.Action, text string) hintPart {
	if action.ID == present.Chapter {
		return hintPart{Text: text}
	}
	return hintPart{Text: text, Action: string(action.ID), Key: action.Keys[0]}
}

// cursorScreens are the screens the arrows move a cursor on: a Step's, and a
// list's to choose from.
var cursorScreens = []present.Screen{
	present.ScreenStep, present.ScreenQuestions, present.ScreenList, present.ScreenReRaise, present.ScreenHandOffCheck,
}

// pageKeys are the keys the page takes from the browser on a screen, as a
// JSON object naming each one's action by its ID: each key whose action, by
// present's list, the page offers there. Off a Step and a list to choose
// from, the arrows scroll, which the browser does itself, so they are left to
// it.
func pageKeys(c present.Context) string {
	keys := map[string]present.ActionID{}
	for _, listed := range present.Actions {
		for _, key := range listed.Keys {
			action, ok := present.ActionFor(c.Screen, key)
			if !ok || !offeredHere(action, c.Screen) {
				continue
			}
			if !slices.Contains(cursorScreens, c.Screen) &&
				(action.ID == present.Up || action.ID == present.Down) {
				continue
			}
			keys[key] = action.ID
		}
	}
	data, _ := json.Marshal(keys)
	return string(data)
}
