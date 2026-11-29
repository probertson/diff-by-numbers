package daemon

import (
	"errors"
	"fmt"
	"slices"

	"github.com/probertson/diff-by-numbers/internal/cursor"
	"github.com/probertson/diff-by-numbers/internal/present"
	"github.com/probertson/diff-by-numbers/internal/review"
)

// The Comment List (l) is a screen every window shows (sharedscreen.go): what
// it lists, and which Comment its cursor is on, are the review's, so a Comment
// chosen in one window is the one edited or withdrawn from any. Re-raising (R)
// is a choice a page makes in its dock, as choosing an Agent Question to
// answer is, and opens the composer over the Comment's own wording, as the
// TUI's editor does (#80).

// ListWire is what the Comment List shows: every Comment, or only those on
// one line or block of a Step (Only), as e lists them where several are; the
// Comment its cursor is on, by its index among those shown (At); and the
// screen leaving it goes back to (From), the review's stop or the conclusion
// screen.
type ListWire struct {
	From Screen          `json:"from"`
	Only *ListFilterWire `json:"only,omitempty"`
	At   int             `json:"at,omitempty"`
}

func (l *ListWire) check() error {
	switch {
	case l.From != ScreenReview && l.From != ScreenConclusion:
		return fmt.Errorf("the Comment List goes back to the review or the conclusion screen, not %q", l.From)
	case l.At < 0:
		return errors.New("the Comment List's cursor is on a Comment it shows, numbered from 0")
	}
	return nil
}

// ListFilterWire narrows the Comment List to the Comments covering any of the
// rows of one file.
type ListFilterWire struct {
	Repository string          `json:"repository"`
	File       string          `json:"file"`
	Rows       []ListedRowWire `json:"rows"`
}

// ListedRowWire is one row the Comment List is narrowed to: a side and a line.
type ListedRowWire struct {
	Side string `json:"side"`
	Line int    `json:"line"`
}

// covers reports whether a Comment covers any of the filter's rows.
func (f ListFilterWire) covers(comment CommentWire) bool {
	return slices.ContainsFunc(f.Rows, func(row ListedRowWire) bool {
		return comment.Covers(f.Repository, f.File, row.Side, row.Line)
	})
}

// listed are the Comments the Comment List shows, in the order the view holds
// them, and the one its cursor is on, kept on one of them as the list loses
// some.
func listed(view ViewWire, list ListWire) ([]CommentWire, int) {
	shown := view.Comments
	if list.Only != nil {
		shown = nil
		for _, comment := range view.Comments {
			if list.Only.covers(comment) {
				shown = append(shown, comment)
			}
		}
	}
	return shown, min(list.At, max(len(shown)-1, 0))
}

// theList is the Comment List while every window shows it, or false while
// they show any other screen.
func (d *Daemon) theList(session *review.Session) (ListWire, bool) {
	place := d.places.get(session.ReviewID())
	if place.screen != ScreenList || place.list == nil {
		return ListWire{}, false
	}
	return *place.list, true
}

// showList puts every window on the Comment List as it is to show.
func (d *Daemon) showList(session *review.Session, list ListWire) {
	d.showScreen(session.ReviewID(), ScreenWire{Screen: ScreenList, List: &list})
}

// openList opens the Comment List, unnarrowed and from the top, as the TUI's
// l does. The page opens it from a stop, so leaving it goes back to one.
func openList(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	d.showList(session, ListWire{From: ScreenReview})
	return ActedWire{}, nil
}

// listMove is an arrow on the Comment List, which moves its cursor through the
// Comments it shows.
func listMove(d *Daemon, session *review.Session, by int) (ActedWire, error) {
	list, _ := d.theList(session)
	var shown []CommentWire
	_ = d.locked(func() error {
		shown, list.At = listed(toViewWire(session.View()), list)
		return nil
	})
	if next := min(max(list.At+by, 0), max(len(shown)-1, 0)); next != list.At {
		list.At = next
		d.showList(session, list)
	}
	return ActedWire{}, nil
}

// editListed opens the composer on the Comment the list's cursor is on, over
// the list, which the page goes back to once it is saved or canceled.
func editListed(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	list, _ := d.theList(session)
	var opened *composer
	_ = d.locked(func() error {
		shown, at := listed(toViewWire(session.View()), list)
		if len(shown) == 0 {
			return nil
		}
		for _, comment := range session.Comments() {
			if comment.ID == shown[at].ID {
				opened = &composer{
					comment: comment.ID, heading: fmt.Sprintf("Editing #%d · %s", comment.ID, comment.Anchor.Location()),
					quote: quoteOf(comment.Anchor.Lines), text: comment.Note,
				}
			}
		}
		return nil
	})
	if opened == nil {
		return ActedWire{}, nil
	}
	return d.openComposer(session, action.Page, opened), nil
}

// askWithdrawListed asks whether to withdraw the Comment the list's cursor is
// on, as the TUI's list asks.
func askWithdrawListed(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	list, _ := d.theList(session)
	var shown []CommentWire
	at := 0
	_ = d.locked(func() error {
		shown, at = listed(toViewWire(session.View()), list)
		return nil
	})
	if len(shown) == 0 {
		return ActedWire{}, nil
	}
	d.ask(session, action.Page, confirmation{prompt: present.DeleteCommentPrompt, comment: shown[at].ID})
	return ActedWire{}, nil
}

// withdrawListed withdraws a Comment on the list, the y/n asked of it
// answered, and moves the list's cursor up onto the one before where it is,
// as the TUI's list does.
func withdrawListed(d *Daemon, session *review.Session, comment int) (ActedWire, error) {
	list, _ := d.theList(session)
	withdrawn := false
	err := d.locked(func() error {
		_, at := listed(toViewWire(session.View()), list)
		if err := session.WithdrawComment(comment); err != nil {
			return err
		}
		list.At, withdrawn = max(at-1, 0), true
		return nil
	})
	if err != nil || !withdrawn {
		return ActedWire{}, err
	}
	d.showList(session, list)
	return ActedWire{Status: "Comment withdrawn"}, nil
}

// closeList leaves the Comment List, for the screen it was opened from.
func closeList(d *Daemon, session *review.Session, _ ActionWire) (ActedWire, error) {
	list, _ := d.theList(session)
	d.showScreen(session.ReviewID(), ScreenWire{Screen: list.From})
	return ActedWire{}, nil
}

// listOnCursor opens the Comment List narrowed to the Comments on where the
// cursor rests, which e does where there are several to choose from. It is
// called under the lock, and answers the list for the caller to show once the
// lock is let go.
func listOnCursor(session *review.Session, view ViewWire, c cursor.Cursor) ListWire {
	row := c.Current()
	excerpt, _ := excerptOfRow(session, view, row)
	only := &ListFilterWire{Repository: excerpt.Repository, File: excerpt.File}
	for _, ref := range rowRefs(row, excerpt) {
		only.Rows = append(only.Rows, ListedRowWire{Side: ref.Side, Line: ref.Line})
	}
	return ListWire{From: ScreenReview, Only: only}
}

// reRaiseChoice is a page choosing which decline or answer to re-raise: the
// one it is on, among those reRaisable offers.
type reRaiseChoice struct {
	at int
}

// reRaisable are the previous round's resolutions the Reviewer can still push
// back on, as the TUI's picker offers them: those the agent declined or only
// answered, with no Comment standing against them this round.
func reRaisable(view ViewWire) []DispositionWire {
	standing := map[int]bool{}
	for _, comment := range view.Comments {
		if comment.ReRaised() {
			standing[comment.ReRaisedFrom] = true
		}
	}
	var out []DispositionWire
	for _, disposition := range view.Dispositions {
		if status := present.CommentStatus(disposition.Status); (status == "declined" || status == "answered") &&
			!standing[disposition.CommentID] {
			out = append(out, disposition)
		}
	}
	return out
}

// openReRaise opens the choice of a decline or an answer to re-raise, or says
// why there is none, as the TUI's R does.
func openReRaise(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	var view ViewWire
	_ = d.locked(func() error {
		view = toViewWire(session.View())
		return nil
	})
	if len(reRaisable(view)) == 0 {
		// Two different nothings: the agent turned nothing down, or the
		// Reviewer has already pushed back on everything it did.
		for _, disposition := range view.Dispositions {
			if status := present.CommentStatus(disposition.Status); status == "declined" || status == "answered" {
				return ActedWire{Status: "every declined or answered Comment is already re-raised"}, nil
			}
		}
		return ActedWire{Status: "no declined or answered Comments to re-raise"}, nil
	}
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) {
		held.choosing, held.reRaising = nil, &reRaiseChoice{}
	})
	d.changed(session.ReviewID())
	return ActedWire{}, nil
}

// reRaiseOffer is what a page choosing a resolution to re-raise is offered,
// and the one it is on, or false where it is choosing none.
func (d *Daemon) reRaiseOffer(session *review.Session, page string) ([]DispositionWire, int, bool) {
	held, ok := d.windows.page(session.ReviewID(), page)
	if !ok || held.reRaising == nil {
		return nil, 0, false
	}
	var offered []DispositionWire
	_ = d.locked(func() error {
		offered = reRaisable(toViewWire(session.View()))
		return nil
	})
	return offered, min(held.reRaising.at, max(len(offered)-1, 0)), len(offered) > 0
}

// reRaiseMove is an arrow on the choice of a resolution to re-raise.
func reRaiseMove(d *Daemon, session *review.Session, action ActionWire, by int) (ActedWire, error) {
	offered, at, _ := d.reRaiseOffer(session, action.Page)
	next := min(max(at+by, 0), max(len(offered)-1, 0))
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) {
		if held.reRaising != nil {
			held.reRaising.at = next
		}
	})
	d.changed(session.ReviewID())
	return ActedWire{}, nil
}

// reRaiseChosen opens the composer on the resolution chosen, over the
// Comment's original wording: the Reviewer read the agent's reasoning, and a
// push-back that answers it lands better than the same sentence repeated.
func reRaiseChosen(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	offered, at, ok := d.reRaiseOffer(session, action.Page)
	if !ok {
		return ActedWire{}, nil
	}
	var opened *composer
	_ = d.locked(func() error {
		for _, disposition := range session.Dispositions() {
			if comment := disposition.Comment; comment.ID == offered[at].CommentID {
				opened = &composer{
					reRaise: comment.ID, heading: fmt.Sprintf("Re-raising #%d · %s", comment.ID, comment.Anchor.Location()),
					quote: quoteOf(comment.Anchor.Lines), text: comment.Note,
				}
			}
		}
		return nil
	})
	if opened == nil {
		return ActedWire{}, nil
	}
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) { held.reRaising = nil })
	return d.openComposer(session, action.Page, opened), nil
}

// closeReRaise leaves the choice of a resolution to re-raise.
func closeReRaise(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) { held.reRaising = nil })
	d.changed(session.ReviewID())
	return ActedWire{}, nil
}

// listData is the Comment List as the page draws it, in place of the stop.
type listData struct {
	Title string
	Items []listItem
}

// listItem is one Comment of the list: where it was raised, as much of what
// it quotes as the list shows (More counting the lines left out), and its
// note.
type listItem struct {
	Where, Location string
	Quote           string
	More            int
	Note            string
	Chosen          bool
}

// listQuoted is how many lines of a Comment's Anchor the list quotes, as the
// TUI's does (listAnchorCap): the whole of it is in the composer, one e away.
const listQuoted = 5

// newListData is the Comment List as the TUI's draws it. It is called under
// the lock.
func newListData(session *review.Session, view ViewWire, list ListWire) *listData {
	shown, at := listed(view, list)
	data := &listData{Title: pluralComments(len(shown))}
	if list.Only != nil && len(list.Only.Rows) > 0 {
		data.Title = fmt.Sprintf("%s on %s:%d", pluralComments(len(shown)), list.Only.File, list.Only.Rows[0].Line)
	}
	anchors := map[int]review.Anchor{}
	for _, comment := range session.Comments() {
		anchors[comment.ID] = comment.Anchor
	}
	for i, comment := range shown {
		where := comment.Stepless()
		if where == "" {
			where = fmt.Sprintf("Step %d", comment.Step)
		}
		lines := anchors[comment.ID].Lines
		item := listItem{Where: where, Location: comment.Location, Note: comment.Note, Chosen: i == at}
		if len(lines) > listQuoted {
			item.More, lines = len(lines)-listQuoted, lines[:listQuoted]
		}
		item.Quote = quoteOf(lines)
		data.Items = append(data.Items, item)
	}
	return data
}

func pluralComments(n int) string {
	if n == 1 {
		return "1 Comment"
	}
	return fmt.Sprintf("%d Comments", n)
}

// reRaiseData is the choice of a resolution to re-raise, as the dock draws
// it: what the Reviewer asked and what the agent said back, which is what
// they weigh before pushing.
type reRaiseData struct {
	Items []reRaiseItem
}

type reRaiseItem struct {
	ID       int
	Location string
	Note     string
	Said     string
	Response string
	Chosen   bool
}

func newReRaiseData(offered []DispositionWire, at int) *reRaiseData {
	data := &reRaiseData{}
	for i, disposition := range offered {
		said := "agent declined:"
		if present.CommentStatus(disposition.Status) == "answered" {
			said = "agent answered:"
		}
		data.Items = append(data.Items, reRaiseItem{
			ID: disposition.CommentID, Location: disposition.Location, Note: disposition.Note,
			Said: said, Response: disposition.Response, Chosen: i == at,
		})
	}
	return data
}
