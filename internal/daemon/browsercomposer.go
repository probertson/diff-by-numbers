package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/probertson/diff-by-numbers/internal/cursor"
	"github.com/probertson/diff-by-numbers/internal/present"
	"github.com/probertson/diff-by-numbers/internal/review"
)

// The page writes every Comment and Answer in one composer, docked above its
// keybar (#205): a new Comment, an edit of one, or an Answer. dbn holds what
// each page's composer is open for and draws it, and the page holds what is
// typed until it is saved (#204), so nothing half-written leaves the page.
//
// Each window tells dbn when it opens or closes a text box, never what is in
// it (#200): a page by the actions that open and close its composer, under the
// id dbn gave it when it loaded, and a TUI window by its report to /draft. A
// window with a draft open holds still while the cursor moves elsewhere, so
// its draft stays where it began; Hand Off warns of a draft in another window
// (#218).

// DraftWire is a window with a draft open, as the view lists them: its id, and
// whether it is a page or a TUI window.
type DraftWire struct {
	Window string `json:"window"`
	Page   bool   `json:"page,omitempty"`
}

// DraftReportWire is a TUI window's report that it has opened a text box on a
// review, or closed it: the window's own id, and whether one is open now. A
// window repeats its report of one open with each poll (windows.draftHold).
type DraftReportWire struct {
	Window string `json:"window"`
	Open   bool   `json:"open,omitempty"`
}

func (r *DraftReportWire) check() error {
	if r.Window == "" {
		return fmt.Errorf("a draft is a window's, which the report names")
	}
	return nil
}

// windows holds what dbn knows of the windows open on each review beside the
// cursor they share: which have a draft open, and what each page's dock holds.
type windows struct {
	mu sync.Mutex
	of map[string]map[string]*window
	// draftHold is how long a TUI window's draft is listed after its last
	// report of it, which it sends again with each poll: a window killed
	// with a note open never says it closed.
	draftHold time.Duration
}

// defaultDraftHold is how long a TUI window's draft outlives its last report:
// a few of its once-a-second polls.
const defaultDraftHold = 5 * time.Second

// WithDraftHold changes how long a TUI window's draft outlives its last
// report, so a test can watch it lapse.
func WithDraftHold(hold time.Duration) Option {
	return func(d *Daemon) { d.windows.draftHold = hold }
}

// window is one window open on a review: a page, or a TUI window that has
// reported a draft. A TUI window's draft is what it reports; a page's is its
// composer, and the page may instead be choosing an Agent Question to answer
// or a resolution to re-raise, and asking a y/n over either a choice or the
// Comment List. checking is the item of the Hand Off check a page is on, while
// the check is open (browserhandoff.go). streams counts a page's change
// streams open: a page reconnecting opens its next before dbn sees the last
// one drop. reported is when a TUI window last reported its draft open.
type window struct {
	page       bool
	drafting   bool
	reported   time.Time
	composer   *composer
	choosing   *questionChoice
	reRaising  *reRaiseChoice
	confirming *confirmation
	checking   int
	streams    int
}

// confirmation is the y/n a page asks before it withdraws what cannot be got
// back, as the TUI asks it: the prompt, and the Comment or carried-over
// question it would withdraw, by id, so the answer withdraws what was asked
// about however the list has moved since.
type confirmation struct {
	prompt   string
	comment  int
	question int
}

// composer is what a page's composer is open for: a new Comment on an Anchor,
// an edit of a Comment, a re-raise of a previous round's Comment, or an Answer
// to an Agent Question; the line that names its place, what it quotes and the
// text it opens with; the places on the page it is anchored to, which stay
// lit while the page holds still; and the stop it was opened at, by position.
type composer struct {
	request  anchorRequest
	comment  int
	reRaise  int
	question *QuestionWire
	heading  string
	quote    string
	text     string
	places   []string
	position int
}

// questionChoice is a page choosing which of the Agent Questions at a stop to
// answer: the stop, and the question it is on.
type questionChoice struct {
	position, intro int
	at              int
}

// newPage gives a page opened on a review the id it acts and follows under:
// a random one, since following under a page's id lets go of its draft when
// the stream closes, and any website can open one.
func (w *windows) newPage(reviewID string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := "page-" + hex.EncodeToString(b)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.on(reviewID)[id] = &window{page: true}
	return id
}

// on is a review's windows, made when it has none. It is called under the
// lock.
func (w *windows) on(reviewID string) map[string]*window {
	if w.of == nil {
		w.of = map[string]map[string]*window{}
	}
	if w.of[reviewID] == nil {
		w.of[reviewID] = map[string]*window{}
	}
	return w.of[reviewID]
}

// page is a copy of a page dbn gave an id on a review, or false for none.
func (w *windows) page(reviewID, id string) (window, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	held, ok := w.of[reviewID][id]
	if !ok || !held.page {
		return window{}, false
	}
	return *held, true
}

// changePage changes what a page's dock holds, if dbn knows the page.
func (w *windows) changePage(reviewID, id string, change func(*window)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if held, ok := w.of[reviewID][id]; ok && held.page {
		change(held)
	}
}

// reportDraft records a TUI window's draft opened or closed.
func (w *windows) reportDraft(reviewID string, report DraftReportWire) {
	w.mu.Lock()
	defer w.mu.Unlock()
	windows := w.on(reviewID)
	if held, ok := windows[report.Window]; ok && held.page {
		return
	}
	if !report.Open {
		delete(windows, report.Window)
		return
	}
	windows[report.Window] = &window{drafting: true, reported: time.Now()}
}

// openStream counts a change stream a page opened, which knows the page again
// if dbn let go of it while it was reconnecting.
func (w *windows) openStream(reviewID, id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	windows := w.on(reviewID)
	held, ok := windows[id]
	if !ok {
		held = &window{page: true}
		windows[id] = held
	}
	if held.page {
		held.streams++
	}
}

// closeStream counts a page's change stream closed and, once it has none
// open, lets go of the page, with its draft and anything else its dock
// holds: a page closed or lost holds no draft. A stream that drops while the
// page follows on a newer one leaves the page alone.
func (w *windows) closeStream(reviewID, id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	held, ok := w.of[reviewID][id]
	if !ok || !held.page {
		return
	}
	held.streams--
	if held.streams <= 0 {
		delete(w.of[reviewID], id)
	}
}

// leaveChoices closes every page's choice on a review, of a question to
// answer or a resolution to re-raise, and any y/n asked over it or over the
// Comment List, leaving any composer open.
func (w *windows) leaveChoices(reviewID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, held := range w.of[reviewID] {
		held.choosing, held.reRaising, held.confirming = nil, nil, nil
	}
}

// drafts are the windows with a draft open on a review, by id.
func (w *windows) drafts(reviewID string) []DraftWire {
	w.mu.Lock()
	defer w.mu.Unlock()
	var drafts []DraftWire
	for id, held := range w.of[reviewID] {
		// A TUI window that has stopped reporting its draft has gone.
		if held.drafting && time.Since(held.reported) > w.draftHold {
			delete(w.of[reviewID], id)
			continue
		}
		if held.drafting || held.composer != nil {
			drafts = append(drafts, DraftWire{Window: id, Page: held.page})
		}
	}
	slices.SortFunc(drafts, func(a, b DraftWire) int { return strings.Compare(a.Window, b.Window) })
	return drafts
}

// newRound closes every page's composer and choice on a review given a new
// Round, whose Steps they were not opened on.
func (w *windows) newRound(reviewID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, held := range w.of[reviewID] {
		held.composer, held.choosing, held.reRaising, held.confirming = nil, nil, nil, nil
	}
}

// forget lets go of the windows of a review dbn has let go of.
func (w *windows) forget(reviewID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.of, reviewID)
}

// reportDraft takes a TUI window's report of a draft it opened or closed, and
// tells the review's pages, whose Hand Off check names it.
func (d *Daemon) reportDraft(session *review.Session, w http.ResponseWriter, r *http.Request) {
	var report DraftReportWire
	if !readReport(w, r, "draft", &report) {
		return
	}
	d.acting.Lock()
	defer d.acting.Unlock()
	d.windows.reportDraft(session.ReviewID(), report)
	d.changed(session.ReviewID())
	fmt.Fprintln(w, "ok")
}

// openComposer opens a page's composer, which every window hears of, as
// they would of a draft opened in a TUI, leaving any choice the page was
// making.
func (d *Daemon) openComposer(session *review.Session, page string, opened *composer) ActedWire {
	return d.openComposerOver(session, page, opened, false)
}

// openComposerOver opens a page's composer as openComposer does, or, with
// overChoice, over the choice of question it was opened from, which the page
// goes back to once the composer closes, as the TUI does.
func (d *Daemon) openComposerOver(session *review.Session, page string, opened *composer, overChoice bool) ActedWire {
	_ = d.locked(func() error {
		opened.position = session.View().Position
		return nil
	})
	d.windows.changePage(session.ReviewID(), page, func(held *window) {
		held.composer, held.reRaising = opened, nil
		if !overChoice {
			held.choosing = nil
		}
	})
	d.changed(session.ReviewID())
	return ActedWire{Draft: true}
}

// closeComposer closes a page's composer.
func (d *Daemon) closeComposer(session *review.Session, page string) {
	d.windows.changePage(session.ReviewID(), page, func(held *window) { held.composer = nil })
	d.changed(session.ReviewID())
}

// onPage is an action only a page dbn gave an id can take, since what it
// opens is that page's alone.
func onPage(take pageHandler) pageHandler {
	return func(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
		if _, ok := d.windows.page(session.ReviewID(), action.Page); !ok {
			return ActedWire{}, fmt.Errorf("%w: no page %q is open on this review", errNotHere, action.Page)
		}
		return take(d, session, action)
	}
}

// openComment opens the composer on a new Comment on the review's selection,
// or on the cursor's row with nothing selected: the Anchor is dbn's, never
// text dragged on the page (#201). It is anchored to the Step it began on.
func openComment(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	var opened *composer
	status := ""
	err := d.locked(func() error {
		view := toViewWire(session.View())
		c, ok := d.heldCursor(session, view)
		var err error
		opened, status, err = commentOn(session, view, c, ok)
		return err
	})
	if err != nil || opened == nil {
		return ActedWire{Status: status}, err
	}
	return d.openComposer(session, action.Page, opened), nil
}

// commentOn is the composer open on a new Comment on a cursor's selection,
// or on its row with nothing selected, or what to tell the Reviewer instead.
// onStep is whether the cursor is over the Step in view, which has somewhere
// for it to stop. It is called under the lock.
func commentOn(session *review.Session, view ViewWire, c cursor.Cursor, onStep bool) (*composer, string, error) {
	if view.Finished {
		return nil, "review is handed off — press r to resume before commenting", nil
	}
	if !onStep || !c.OnCode() {
		return nil, noCodeStatus(c), nil
	}
	run, ok := c.Selection()
	if !ok {
		return nil, present.OneExcerpt, nil
	}
	request := anchorOf(run)
	request.Step = view.Position
	anchor, err := session.Anchor(request.target())
	if err != nil {
		return nil, "", err
	}
	return &composer{
		request: request, heading: "New Comment · " + anchor.Location(),
		quote: quoteOf(anchor.Lines), places: litPlaces(view.Position, c),
	}, "", nil
}

// commentAt opens the composer on a new Comment as openComment does, or, from
// the hover button, on the one block or line at the place it names (#201):
// the review's cursor moves there, and any selection is ended, so the Comment
// is on that alone, on the row the move found. A place not on the Step in
// view is refused.
func commentAt(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	if action.Place == "" {
		return openComment(d, session, action)
	}
	found := false
	var opened *composer
	status := ""
	err := d.moveCursor(session, func(c *cursor.Cursor, session *review.Session) error {
		view := toViewWire(session.View())
		for _, row := range c.Rows() {
			if row.Kind == cursor.Code && pagedAt(view.Position, row).place() == action.Place {
				c.Restore(row)
				c.ClearSelection()
				found = true
				var err error
				opened, status, err = commentOn(session, view, *c, true)
				return err
			}
		}
		return nil
	})
	switch {
	case err != nil:
		return ActedWire{}, err
	case !found:
		return ActedWire{}, fmt.Errorf("%w: no block or line at %q on this Step", errNotHere, action.Place)
	case opened == nil:
		return ActedWire{Status: status}, nil
	}
	return d.openComposer(session, action.Page, opened), nil
}

// commentPlaces are the places on a Step's page of the rows a Comment can be
// on, each a block or line the hover button shows on, space-separated.
func commentPlaces(position int, c cursor.Cursor) string {
	var places []string
	for _, row := range c.Rows() {
		if place := pagedAt(position, row).place(); row.Kind == cursor.Code && place != "" {
			places = append(places, place)
		}
	}
	return strings.Join(places, " ")
}

// openEdit opens the composer on the Comment on the cursor's row, or the
// Comment List narrowed to those on it, to choose from, where there are
// several, as the TUI's e does.
func openEdit(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	var acted ActedWire
	var opened *composer
	var choose *ListWire
	_ = d.locked(func() error {
		view := toViewWire(session.View())
		if view.Finished {
			acted.Status = "review is handed off — press r to resume before editing"
			return nil
		}
		c, ok := d.heldCursor(session, view)
		if !ok || !c.OnCode() {
			acted.Status = noCodeStatus(c)
			return nil
		}
		here := commentsAt(session, view, c)
		switch len(here) {
		case 0:
			acted.Status = "no Comment on this line to edit"
			return nil
		case 1:
		default:
			list := listOnCursor(session, view, c)
			choose = &list
			return nil
		}
		comment := here[0]
		opened = &composer{
			comment: comment.ID, heading: fmt.Sprintf("Editing #%d · %s", comment.ID, comment.Anchor.Location()),
			quote: quoteOf(comment.Anchor.Lines), text: comment.Note, places: litPlaces(view.Position, c),
		}
		return nil
	})
	switch {
	case choose != nil:
		d.showList(session, *choose)
		return acted, nil
	case opened == nil:
		return acted, nil
	}
	return d.openComposer(session, action.Page, opened), nil
}

// commentsAt are the Comments on where the cursor rests: its line or, on a
// block of a formatted Document, any row of the block, as the TUI finds them.
// It is called under the lock.
func commentsAt(session *review.Session, view ViewWire, c cursor.Cursor) []review.Comment {
	row := c.Current()
	excerpt, ok := excerptOfRow(session, view, row)
	if !ok {
		return nil
	}
	refs := rowRefs(row, excerpt)
	wires := map[int]CommentWire{}
	for _, comment := range view.Comments {
		wires[comment.ID] = comment
	}
	var here []review.Comment
	for _, comment := range session.Comments() {
		wire, ok := wires[comment.ID]
		if !ok || wire.Step != view.Position {
			continue
		}
		if slices.ContainsFunc(refs, func(ref cursor.RowRef) bool {
			return wire.Covers(excerpt.Repository, excerpt.File, ref.Side, ref.Line)
		}) {
			here = append(here, comment)
		}
	}
	return here
}

// rowRefs are the lines a row of an Excerpt stands for: its own, or, on a
// block of a formatted Document, every row of the block.
func rowRefs(row cursor.Row, excerpt ExcerptWire) []cursor.RowRef {
	if row.Block == 0 {
		return []cursor.RowRef{{Side: row.Side, Line: row.Number}}
	}
	var refs []cursor.RowRef
	for _, i := range row.Rows {
		refs = append(refs, cursor.RowRef{Side: sideOf(excerpt.Lines[i], excerpt), Line: excerpt.Lines[i].Number})
	}
	return refs
}

// excerptOfRow is the Excerpt a row of the Step in view is in: one of the
// Step's own, or of an Acknowledgement's expansion.
func excerptOfRow(session *review.Session, view ViewWire, row cursor.Row) (ExcerptWire, bool) {
	excerpts := view.Step.Excerpts
	if row.Ack >= 0 {
		views, err := session.ExpandAcknowledgement(view.Position, row.Ack)
		if err != nil {
			return ExcerptWire{}, false
		}
		excerpts = toExcerptWires(views)
	}
	if row.Excerpt < 0 || row.Excerpt >= len(excerpts) {
		return ExcerptWire{}, false
	}
	return excerpts[row.Excerpt], true
}

// quoteOf is what the composer quotes of an Anchor: its lines' text.
func quoteOf(lines []review.Line) string {
	texts := make([]string, 0, len(lines))
	for _, line := range lines {
		texts = append(texts, line.Text)
	}
	return strings.Join(texts, "\n")
}

// litPlaces are the places on the page of the rows a composer is anchored to:
// those selected, or the cursor's with none.
func litPlaces(position int, c cursor.Cursor) []string {
	var places []string
	for i, row := range c.Rows() {
		if !c.InSelection(i) && (c.Selecting() || i != c.At()) {
			continue
		}
		if place := pagedAt(position, row).place(); place != "" && !slices.Contains(places, place) {
			places = append(places, place)
		}
	}
	return places
}

// questionsHere are the Agent Questions the Reviewer can answer at a stop, as
// the TUI offers them: a Step's own, or on the Overview the Round's and any
// carried over from a replaced Round.
func questionsHere(view ViewWire) []QuestionWire {
	switch {
	case view.Step != nil:
		return view.Step.Questions
	case view.Posted && view.Position == 0 && view.ChapterIntro == 0:
		here := slices.Clone(view.RoundQuestions)
		for _, question := range view.Questions {
			if question.CarriedOver {
				here = append(here, question)
			}
		}
		return here
	}
	return nil
}

// openAnswer opens the composer on the one Agent Question here, or the choice
// of the several, where a carried-over question can be withdrawn too.
func openAnswer(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	var view ViewWire
	_ = d.locked(func() error {
		view = toViewWire(session.View())
		return nil
	})
	here := questionsHere(view)
	switch {
	case len(here) == 0:
		return ActedWire{Status: "no Agent Question here to answer"}, nil
	case view.Finished:
		return ActedWire{Status: "review is handed off — press r to resume before answering"}, nil
	case len(here) == 1 && !here[0].CarriedOver:
		return d.openComposer(session, action.Page, answering(here[0])), nil
	}
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) {
		held.choosing, held.reRaising = &questionChoice{position: view.Position, intro: view.ChapterIntro}, nil
	})
	d.changed(session.ReviewID())
	return ActedWire{}, nil
}

// answering is the composer open on an Answer to a question, or a change to
// the one it has.
func answering(question QuestionWire) *composer {
	return &composer{question: &question, heading: "Answering the Agent Question", quote: question.Text, text: question.Answer}
}

// choice is the question a page choosing one is on, among those at the stop
// in view, or false where it is choosing none there.
func (d *Daemon) choice(session *review.Session, page string) ([]QuestionWire, int, bool) {
	held, ok := d.windows.page(session.ReviewID(), page)
	if !ok || held.choosing == nil {
		return nil, 0, false
	}
	var view ViewWire
	_ = d.locked(func() error {
		view = toViewWire(session.View())
		return nil
	})
	if view.Position != held.choosing.position || view.ChapterIntro != held.choosing.intro {
		return nil, 0, false
	}
	here := questionsHere(view)
	return here, min(held.choosing.at, max(len(here)-1, 0)), len(here) > 0
}

// answerChosen opens the composer on the question chosen, over the choice, so
// the Reviewer goes on to the next question once it closes, as in the TUI.
func answerChosen(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	here, at, ok := d.choice(session, action.Page)
	if !ok {
		return ActedWire{}, nil
	}
	return d.openComposerOver(session, action.Page, answering(here[at]), true), nil
}

// withdrawCarried asks whether to withdraw the question chosen, which only a
// question carried over from a replaced Round can be, as the TUI asks.
func withdrawCarried(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	here, at, ok := d.choice(session, action.Page)
	if !ok {
		return ActedWire{}, nil
	}
	if !here[at].CarriedOver {
		return ActedWire{Status: "only a question carried over from a replaced Round can be withdrawn"}, nil
	}
	d.ask(session, action.Page, confirmation{prompt: present.WithdrawQuestionPrompt, question: here[at].ID})
	return ActedWire{}, nil
}

// ask has a page ask a y/n over the screen it shows.
func (d *Daemon) ask(session *review.Session, page string, asked confirmation) {
	d.windows.changePage(session.ReviewID(), page, func(held *window) { held.confirming = &asked })
	d.changed(session.ReviewID())
}

// confirm withdraws what the page's y/n asked about, answered y: the Comment
// its composer is editing, which closes it; the Comment on the list, whose
// cursor moves up onto the one before it as the TUI's does; or the
// carried-over question, leaving the choice of question.
func confirm(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	held, _ := d.windows.page(session.ReviewID(), action.Page)
	asked := held.confirming
	if asked == nil {
		return ActedWire{}, nil
	}
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) { held.confirming = nil })
	if held.composer != nil {
		if err := d.locked(func() error { return session.WithdrawComment(asked.comment) }); err != nil {
			d.changed(session.ReviewID())
			return ActedWire{}, err
		}
		d.closeComposer(session, action.Page)
		return ActedWire{Status: "Comment deleted"}, nil
	}
	if asked.question > 0 {
		if err := d.locked(func() error { return session.WithdrawQuestion(asked.question) }); err != nil {
			d.changed(session.ReviewID())
			return ActedWire{}, err
		}
		d.windows.changePage(session.ReviewID(), action.Page, func(held *window) { held.choosing = nil })
		d.changed(session.ReviewID())
		return ActedWire{Status: "question withdrawn"}, nil
	}
	return withdrawListed(d, session, asked.comment)
}

// decline leaves the page's y/n, answered n, withdrawing nothing.
func decline(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) { held.confirming = nil })
	d.changed(session.ReviewID())
	return ActedWire{}, nil
}

// closeChoice leaves the choice of a question to answer.
func closeChoice(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) { held.choosing = nil })
	d.changed(session.ReviewID())
	return ActedWire{}, nil
}

// orChoice is an arrow, which moves through whatever list the page shows: the
// questions it is choosing from, the resolutions it is choosing one to
// re-raise from, or the Comment List; and otherwise moves as move does.
func orChoice(by int, move pageHandler) pageHandler {
	return func(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
		switch screen, _ := d.pageScreen(session, action.Page); screen {
		case present.ScreenQuestions:
			here, at, _ := d.choice(session, action.Page)
			next := min(max(at+by, 0), len(here)-1)
			d.windows.changePage(session.ReviewID(), action.Page, func(held *window) { held.choosing.at = next })
			d.changed(session.ReviewID())
			return ActedWire{}, nil
		case present.ScreenReRaise:
			return reRaiseMove(d, session, action, by)
		case present.ScreenList:
			return listMove(d, session, by)
		}
		return move(d, session, action)
	}
}

// errNoComposer is an action of the page's composer once dbn has closed it,
// as a new Round or the page's change stream dropping does.
var errNoComposer = fmt.Errorf("%w: this draft was closed", errNotHere)

// composerOf is what a page's composer is open for, or errNoComposer where it
// is closed.
func (d *Daemon) composerOf(session *review.Session, page string) (*composer, error) {
	held, ok := d.windows.page(session.ReviewID(), page)
	if !ok || held.composer == nil {
		return nil, errNoComposer
	}
	return held.composer, nil
}

// saveDraft saves what the page's composer holds, the text the page sends with
// the action, and closes it. An empty Comment or edit sends nothing, as in the
// TUI: Cancel is how one is abandoned, and Delete Comment how one is deleted.
// A composer that could not save stays open, with what was typed.
func saveDraft(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	open, err := d.composerOf(session, action.Page)
	if err != nil {
		return ActedWire{}, err
	}
	var acted ActedWire
	err = d.locked(func() error {
		cleared := strings.TrimSpace(action.Text) == ""
		switch {
		case open.question != nil:
			switch {
			case cleared && open.question.Answer == "":
				return nil
			case cleared && open.question.CarriedOver:
				acted.Status = "a carried-over question keeps its Answer — withdraw it instead"
				return nil
			}
			if err := session.AnswerQuestion(open.question.ID, action.Text); err != nil {
				return err
			}
			acted.Status = "Answer saved"
			if cleared {
				acted.Status = "Answer cleared"
			}
		case open.reRaise > 0:
			// Cleared, the re-raise keeps the Comment's own wording, as it
			// does from the TUI.
			if _, err := session.ReRaise(open.reRaise, strings.TrimSpace(action.Text)); err != nil {
				return err
			}
			acted.Status = fmt.Sprintf("re-raised Comment #%d — it stands again this round", open.reRaise)
		case cleared:
		case open.comment > 0:
			if err := session.EditComment(open.comment, action.Text); err != nil {
				return err
			}
			acted.Status = "Comment updated"
		default:
			if _, err := session.RaiseComment(open.request.target(), action.Text); err != nil {
				return err
			}
			acted.Status = "Comment added"
		}
		return nil
	})
	if err != nil {
		return ActedWire{Draft: true}, err
	}
	d.closeComposer(session, action.Page)
	// Whatever was saved, the selection is done with, as in the TUI's
	// saveNote, where it is still there to end.
	err = d.moveCursor(session, func(c *cursor.Cursor, session *review.Session) error {
		if session.View().Position == open.position {
			c.ClearSelection()
		}
		return nil
	})
	return acted, err
}

// deleteDraft asks whether to delete the Comment the page's composer is
// editing, as the TUI asks; answered y, confirm deletes it. dbn keeps what
// the page sends as typed, which the composer opens with again if the y/n is
// answered n, so the page need not hold still while it asks.
func deleteDraft(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	open, err := d.composerOf(session, action.Page)
	if err != nil {
		return ActedWire{}, err
	}
	if open.comment == 0 {
		return ActedWire{Draft: true, Status: "a new Comment has nothing to delete"}, nil
	}
	d.windows.changePage(session.ReviewID(), action.Page, func(held *window) {
		if held.composer != nil {
			held.composer.text = action.Text
		}
	})
	d.ask(session, action.Page, confirmation{prompt: present.DeleteCommentPrompt, comment: open.comment})
	return ActedWire{}, nil
}

// cancelDraft closes the page's composer, saving nothing.
func cancelDraft(d *Daemon, session *review.Session, action ActionWire) (ActedWire, error) {
	if _, err := d.composerOf(session, action.Page); err != nil {
		return ActedWire{}, err
	}
	d.closeComposer(session, action.Page)
	return ActedWire{}, nil
}

// composerData is the composer as the dock draws it.
type composerData struct {
	Heading, Quote, Text string
	// Answer is whether it is open on an Answer, and Deletes whether on a
	// Comment raised already, which can be deleted. Asking is whether the
	// dock asks a y/n over it, which takes the keys and buttons from it.
	Answer, Deletes, Asking bool
}

// choiceData is the choice of a question to answer, as the dock draws it.
type choiceData struct {
	Questions []choiceItem
}

type choiceItem struct {
	ID          int
	Text        string
	Answer      string
	CarriedOver bool
	Chosen      bool
}

// composerKeybar is the keybar while the composer is open: only save, cancel
// and new line, by the browser's keys for a text box, which the page keeps
// there rather than the TUI's (#199).
func composerKeybar() *keybarData {
	part := func(action present.ActionID, key string) hintPart {
		return hintPart{Text: key, Action: string(action)}
	}
	return &keybarData{Own: []hintData{
		{Parts: []hintPart{part(present.Save, "⌘/ctrl+enter")}, Label: "save"},
		{Parts: []hintPart{part(present.Cancel, "<esc>")}, Label: "cancel"},
		// The text box adds the line itself; a click has nowhere to add it.
		{Parts: []hintPart{{Text: "enter"}}, Label: "new line"},
	}}
}

// composerKeys are the keys the page takes while the composer is open, which
// are none of a text box's own: only esc, to cancel from outside it. In the
// box, the page takes cmd/ctrl+enter and esc itself, and leaves enter to add a
// line.
const composerKeys = `{"esc":"cancel"}`
