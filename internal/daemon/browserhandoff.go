package daemon

import (
	"fmt"

	"github.com/probertson/diff-by-numbers/internal/present"
	"github.com/probertson/diff-by-numbers/internal/review"
)

// The page hands off as the TUI does. With anything outstanding, h opens the
// Hand Off check first: a screen every window shows (#204), which the page
// draws in its dock behind the orange divider (#205). It lists the Agent
// Questions left unanswered (ADR-0017) and any draft open in another window
// (#200), with Back, Go to it and Hand off anyway. It is a check, not a gate.

// finish hands the Round off to the Authoring Agent, from whichever window.
// A Hand Off is one of the events a `dbn wait` is waiting for, so it wakes
// every poll open on the review. Whether the agent is told is then a fact
// about this Hand Off, not an earlier one the Reviewer since took back. It is
// called under the lock.
func (d *Daemon) finish(session *review.Session) error {
	if err := session.Finish(); err != nil {
		return err
	}
	d.waitersOf(session.ReviewID()).told = false
	d.wake(session.ReviewID())
	// Nothing is left to check, and once resumed the review is back at its
	// stop.
	if d.places.get(session.ReviewID()).screen != ScreenInbox {
		d.toScreen(session.ReviewID(), ScreenReview)
	}
	return nil
}

// reopen resumes a review handed off, from whichever window, and has every
// window leave the handed-off screen with it. It is called under the lock.
func (d *Daemon) reopen(session *review.Session) error {
	if err := session.Reopen(); err != nil {
		return err
	}
	if d.places.get(session.ReviewID()).screen != ScreenInbox {
		d.toScreen(session.ReviewID(), ScreenReview)
	}
	return nil
}

// toScreen shows a screen in every window open on a review, as showScreen
// does one a window reports.
func (d *Daemon) toScreen(reviewID string, screen Screen) {
	d.showScreen(reviewID, ScreenWire{Screen: screen})
}

// outstanding is one thing the Hand Off check lists: an Agent Question left
// unanswered, or a draft open in another window.
type outstanding struct {
	question *QuestionWire
	draft    *DraftWire
}

// outstandingFor is what the Hand Off check lists for a window, in order: the
// Round's unanswered Agent Questions, then the drafts open in every window
// but this one, whose own draft it would never be shown over.
func (d *Daemon) outstandingFor(session *review.Session, window string) []outstanding {
	var view ViewWire
	_ = d.locked(func() error {
		view = toViewWire(session.View())
		return nil
	})
	var items []outstanding
	for _, question := range view.Questions {
		if !question.Answered() {
			items = append(items, outstanding{question: &question})
		}
	}
	for _, draft := range d.windows.drafts(session.ReviewID()) {
		if draft.Window != window {
			items = append(items, outstanding{draft: &draft})
		}
	}
	return items
}

// handOff hands off, or opens the Hand Off check first with anything
// outstanding.
func handOff(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	if len(d.outstandingFor(session, action.Page)) == 0 {
		return handOffAnyway(d, session, action)
	}
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) { held.checking = 0 })
	d.toScreen(session.ReviewID(), ScreenHandOffCheck)
	return ActedWire{}, nil
}

// handOffAnyway hands off, whatever is outstanding.
func handOffAnyway(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	if err := d.locked(func() error { return d.finish(session) }); err != nil {
		return ActedWire{}, err
	}
	d.changed(session.ReviewID())
	return ActedWire{}, nil
}

// closeCheck leaves the Hand Off check for the screen it was opened from.
func closeCheck(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	d.leaveCheck(session.ReviewID())
	return ActedWire{}, nil
}

func (d *Daemon) leaveCheck(reviewID string) {
	back := d.places.get(reviewID).checkedFrom
	if back != ScreenConclusion {
		back = ScreenReview
	}
	d.toScreen(reviewID, back)
}

// checked is the item of the Hand Off check a page is on, among those it
// lists, or false for none.
func (d *Daemon) checked(session *review.Session, page string) ([]outstanding, int, bool) {
	items := d.outstandingFor(session, page)
	if len(items) == 0 {
		return nil, 0, false
	}
	held, _ := d.windows.page(session.ReviewID(), page)
	return items, min(held.checking, len(items)-1), true
}

// goToChecked goes to where the item of the check the page is on can be dealt
// with: the stop a question was asked at. A draft is finished in the window
// it is open in, so for one the page goes back to where it was.
func goToChecked(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	items, at, ok := d.checked(session, action.Page)
	if !ok {
		d.leaveCheck(session.ReviewID())
		return ActedWire{}, nil
	}
	if items[at].draft != nil {
		d.leaveCheck(session.ReviewID())
		return ActedWire{Status: "finish the draft in the window it is open in"}, nil
	}
	// The Overview, for a question asked on the Round.
	if err := d.locked(func() error { return session.GoTo(items[at].question.Step) }); err != nil {
		return ActedWire{}, err
	}
	d.toScreen(session.ReviewID(), ScreenReview)
	return ActedWire{}, nil
}

// orCheck is an arrow, which moves through what the Hand Off check lists
// while it is open, and otherwise moves as move does.
func orCheck(by int, move pageHandler) pageHandler {
	return func(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
		if screen, _ := d.pageScreen(session, action.Page); screen != present.ScreenHandOffCheck {
			return move(d, session, action)
		}
		items, at, ok := d.checked(session, action.Page)
		if !ok {
			return ActedWire{}, nil
		}
		next := min(max(at+by, 0), len(items)-1)
		d.windows.changePage(session.ReviewID(), action.Page, func(held *window) { held.checking = next })
		d.changed(session.ReviewID())
		return ActedWire{}, nil
	}
}

// advanceStop goes on to the next stop. Past the last Step is the conclusion
// screen, which dbn holds no stop for: it stays on the last Step.
func advanceStop(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	var last bool
	_ = d.locked(func() error {
		view := toViewWire(session.View())
		last = view.Step != nil && view.Position == view.StepCount
		return nil
	})
	if last {
		d.toScreen(session.ReviewID(), ScreenConclusion)
		return ActedWire{}, nil
	}
	return stopMove((*review.Session).Advance)(d, session, action)
}

// leaveConclusion goes back from the conclusion screen to the last Step,
// which dbn never left.
func leaveConclusion(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	d.toScreen(session.ReviewID(), ScreenReview)
	return ActedWire{}, nil
}

// toOverview goes to the Overview, from the conclusion screen too.
func toOverview(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	if d.places.get(session.ReviewID()).screen == ScreenConclusion {
		d.toScreen(session.ReviewID(), ScreenReview)
	}
	return stopMove(func(s *review.Session) error { return s.GoTo(0) })(d, session, action)
}

// resume reopens a review handed off, for more to be added or changed before
// it is handed off again.
func resume(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	var finished bool
	_ = d.locked(func() error {
		finished = toViewWire(session.View()).Finished
		return nil
	})
	if !finished {
		return ActedWire{}, nil
	}
	if err := d.locked(func() error { return d.reopen(session) }); err != nil {
		return ActedWire{}, err
	}
	d.changed(session.ReviewID())
	return ActedWire{Status: "review resumed — add or change anything, then h to hand off again"}, nil
}

// conclusionData is the conclusion screen, as the TUI's reads: what goes back
// to the agent at Hand Off, a line each for the Comments and the Agent
// Questions, or that nothing does.
type conclusionData struct {
	Going   []string
	Nothing bool
}

func newConclusionData(view ViewWire) *conclusionData {
	data := &conclusionData{}
	if raised := len(view.Comments); raised > 0 {
		data.Going = append(data.Going, plural(raised, "Comment")+" for your agent")
	}
	answered, unanswered := 0, 0
	for _, question := range view.Questions {
		if question.Answered() {
			answered++
		} else {
			unanswered++
		}
	}
	switch {
	case answered > 0 && unanswered > 0:
		data.Going = append(data.Going, fmt.Sprintf("%s answered and %d unanswered", plural(answered, "agent question"), unanswered))
	case answered > 0:
		data.Going = append(data.Going, plural(answered, "agent question")+" answered")
	case unanswered > 0:
		data.Going = append(data.Going, plural(unanswered, "agent question")+" left unanswered")
	}
	// Agent Questions go back whether answered or not, so a Round that asked
	// any is never the end of the review at Hand Off (ADR-0017).
	data.Nothing = len(data.Going) == 0
	return data
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// checkData is the Hand Off check, as the dock draws it.
type checkData struct {
	Items []checkItem
}

// checkItem is one thing the check lists: what it is, and where.
type checkItem struct {
	What, Where string
	Chosen      bool
}

// newCheckData is the Hand Off check a page draws, on the item it is on.
func newCheckData(items []outstanding, at int) *checkData {
	data := &checkData{}
	for i, item := range items {
		listed := checkItem{Chosen: i == at}
		switch {
		case item.question != nil:
			listed.What = fmt.Sprintf("An Agent Question you haven't answered, asked %s", askedWhere(item.question.Step))
			listed.Where = item.question.Text
		case item.draft.Page:
			listed.What, listed.Where = "A draft is open in another window", "another browser page"
		default:
			listed.What, listed.Where = "A draft is open in another window", "a TUI window"
		}
		data.Items = append(data.Items, listed)
	}
	return data
}

// askedWhere is where a question was asked, as the check names it.
func askedWhere(step int) string {
	if step == 0 {
		return "with the Brief"
	}
	return "on " + present.AskedWhere(step)
}
