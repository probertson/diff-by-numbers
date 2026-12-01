package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/probertson/diff-by-numbers/internal/cursor"
	"github.com/probertson/diff-by-numbers/internal/present"
	"github.com/probertson/diff-by-numbers/internal/review"
)

// The Browser App: a page per Review, drawn on the daemon's own port, that
// shows the stop the Reviewer is at and follows every move made in any
// window, and from which the Reviewer acts as from the TUI. The page is
// rendered here from the same view the TUI draws (ViewWire) rather than from
// a JSON API of its own (#139), and the only thing it posts is an action for
// dbn to take (browseract.go).
//
// Routes, beside the Reviewer's endpoints:
//   - /reviews/{review}/page         the whole page
//   - /reviews/{review}/page/stop    the stop the Reviewer is at, with the
//     keybar docked under it, which the page's script swaps in
//   - /reviews/{review}/page/events  the review's change stream (server-sent
//     events)
//   - /reviews/{review}/page/action  an action for dbn to take, posted by the
//     page (browseract.go)
//   - /reviews/{review}/page/image/{file}?repository={root}  an image a
//     Document refers to (browserimage.go)
//
// and four a TUI posts to, none changing anything of the review itself, which
// tell dbn where the Reviewer is beside the stop the review holds (pagePlaces):
//   - /reviews/{review}/screen, its report of a screen dbn holds no stop
//     for, which the page then names, or of one every window shows
//     (sharedscreen.go);
//   - /reviews/{review}/cursor, its report of where its cursor is each time
//     it moves, which the page brightens (#187) and every other window
//     follows (heldcursor.go);
//   - /reviews/{review}/reading, its report of the reading aids that change
//     where the cursor can stop, which every other window follows;
//   - /reviews/{review}/draft, its report of a Comment or an Answer it began
//     writing or stopped writing (browsercomposer.go).

// PagePath is where a review's page is served, under the daemon's base URL. The
// TUI opens and shows it; the daemon serves it.
func PagePath(reviewID string) string { return "/reviews/" + reviewID + "/page" }

// pageEvent is an event on a review's change stream: its name, and the data
// the page reads from it.
type pageEvent struct {
	name, data string
}

// redrawEvent tells a page to fetch its stop again: the Reviewer moved, or
// something the stop draws changed. It carries nothing, since the page always
// reads what is current; an event with no data is never dispatched, so its
// data is its name.
var redrawEvent = pageEvent{name: "redraw", data: "redraw"}

// cursorEvent tells a page the review's cursor moved, and where to: the cursor
// as it now is, the place on the page it is at (CursorWire.place), and every
// place lit with it, the whole of a selection, which the page's script
// brightens without fetching anything.
func cursorEvent(cursor CursorWire, lit []string) pageEvent {
	data, _ := json.Marshal(struct {
		CursorWire
		Place string   `json:"place"`
		Lit   []string `json:"lit,omitempty"`
	}{cursor, cursor.place(), lit})
	return pageEvent{name: "cursor", data: string(data)}
}

// pageFeed is every open page's subscription to its review's change stream.
type pageFeed struct {
	mu   sync.Mutex
	subs map[string]map[chan pageEvent]struct{}
}

// subscribe opens a subscription to a review's events, and returns the
// function that closes it.
func (f *pageFeed) subscribe(reviewID string) (<-chan pageEvent, func()) {
	events := make(chan pageEvent, 8)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.subs == nil {
		f.subs = map[string]map[chan pageEvent]struct{}{}
	}
	if f.subs[reviewID] == nil {
		f.subs[reviewID] = map[chan pageEvent]struct{}{}
	}
	f.subs[reviewID][events] = struct{}{}
	return events, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.subs[reviewID], events)
		if len(f.subs[reviewID]) == 0 {
			delete(f.subs, reviewID)
		}
	}
}

// publish sends an event to every page open on a review. It never blocks: a
// page that has fallen behind drops it, and draws what is current, cursor
// included, on the next redraw.
func (f *pageFeed) publish(reviewID string, event pageEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for events := range f.subs[reviewID] {
		select {
		case events <- event:
		default:
		}
	}
}

// changed tells the pages open on a review that what they draw may have
// changed.
func (d *Daemon) changed(reviewID string) { d.pages.publish(reviewID, redrawEvent) }

// mutate makes a Reviewer's change to a review under the lock, and answers it:
// a conflict for a change the review refuses, or else "ok", once the review's
// pages are told. Every Reviewer endpoint that changes what a page draws goes
// through here, so none can forget to tell them.
func (d *Daemon) mutate(session *review.Session, w http.ResponseWriter, change func() error) {
	if err := d.locked(change); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	d.changed(session.ReviewID())
	fmt.Fprintln(w, "ok")
}

// Screen is a screen a window shows for a review beside the stop dbn holds:
// the conclusion screen, which leaves dbn on the last Step; the Inbox, which
// is the window's, not the review's; and the screens every window shows at
// once (sharedScreens). On any other screen (ScreenReview) the page draws the
// stop dbn holds.
type Screen string

const (
	ScreenReview     Screen = "review"
	ScreenConclusion Screen = "conclusion"
	ScreenInbox      Screen = "inbox"
	// ScreenList is the Comment List.
	ScreenList Screen = "list"
	// ScreenHandOffCheck lists what is outstanding before a Hand Off.
	ScreenHandOffCheck Screen = "hand-off-check"
)

// ScreenWire is which screen a window shows for a review, as a TUI reports
// it and, for a screen every window shows, as the view hands it on: with
// what the screen shows, where it shows more than its name (the Comment
// List's ListWire).
type ScreenWire struct {
	Screen Screen    `json:"screen"`
	List   *ListWire `json:"list,omitempty"`
}

func (s *ScreenWire) check() error {
	switch s.Screen {
	case ScreenReview, ScreenConclusion, ScreenHandOffCheck, ScreenInbox:
		return nil
	case ScreenList:
		if s.List == nil {
			return errors.New("the Comment List is reported with what it shows")
		}
		return s.List.check()
	}
	return fmt.Errorf("no screen %q", s.Screen)
}

// CursorWire is where the TUI's cursor is on a Step, as the TUI reports it and
// the page reads it: a block of a Document Excerpt, or a line (a side and a
// line number). Step is the review's position the cursor was reported at, so a
// cursor left on one Step is never drawn on another. Acknowledgement is the
// Acknowledgement whose stop or expanded code the cursor is in, numbered from
// 1, or 0 for the Step's own Excerpts. Excerpt is the Excerpt it is in, among
// the Step's own or that expansion's, or -1 for an Acknowledgement's stop, or
// anywhere else that is in no Excerpt.
type CursorWire struct {
	Step            int    `json:"step"`
	Acknowledgement int    `json:"acknowledgement,omitempty"`
	Excerpt         int    `json:"excerpt"`
	Block           int    `json:"block,omitempty"`
	Side            string `json:"side,omitempty"`
	Line            int    `json:"line,omitempty"`
}

func (c *CursorWire) check() error {
	switch {
	case c.Step < 1:
		return errors.New("a cursor is on a Step, numbered from 1")
	case c.Acknowledgement < 0:
		return errors.New("an Acknowledgement is numbered from 1")
	case c.Excerpt < -1:
		return fmt.Errorf("no Excerpt %d", c.Excerpt)
	case c.Excerpt == -1 || c.Block > 0:
		return nil
	case c.Line < 1:
		return errors.New("a cursor in an Excerpt is on a block or a line")
	}
	switch review.Side(c.Side) {
	case review.OldSide, review.NewSide, review.PreviousSide:
		return nil
	}
	return fmt.Errorf("no side %q", c.Side)
}

// place is where on the page the cursor is (placeOfBlock, placeOfLine,
// placeOfAcknowledgement), or "" for anywhere the page does not draw.
func (c CursorWire) place() string {
	switch {
	case c.Excerpt < 0 && c.Acknowledgement > 0:
		return placeOfAcknowledgement(c.Step, c.Acknowledgement)
	case c.Excerpt < 0:
		return ""
	case c.Block > 0:
		return placeOfBlock(c.Step, c.Acknowledgement, c.Excerpt, c.Block)
	}
	return placeOfLine(c.Step, c.Acknowledgement, c.Excerpt, c.Side, c.Line)
}

// placeOfBlock and placeOfLine name the places on a Step's page the TUI's
// cursor can be at: a block of one of its Excerpts, or a line of one, in the
// Step's own Excerpts or (ack, from 1) an expanded Acknowledgement's. Each
// element the page draws carries the places it is at (data-place), so the
// daemon, marking the cursor as it draws a stop, and the page's script, marking
// it on a cursor event, find the same elements by name alone. The Step is in
// the name, so a cursor on another Step is at nothing drawn.
func placeOfBlock(step, ack, excerpt, block int) string {
	return fmt.Sprintf("%s.b%d", excerptPlace(step, ack, excerpt), block)
}

func placeOfLine(step, ack, excerpt int, side string, line int) string {
	return fmt.Sprintf("%s.%s%d", excerptPlace(step, ack, excerpt), side, line)
}

// placeOfAcknowledgement is the place of an Acknowledgement's stop (ack, from
// 1), which the page draws as its heading.
func placeOfAcknowledgement(step, ack int) string {
	return fmt.Sprintf("%d.a%d", step, ack)
}

// excerptPlace names an Excerpt of a Step's page: one of the Step's own (ack
// 0), or one of an expanded Acknowledgement's.
func excerptPlace(step, ack, excerpt int) string {
	if ack > 0 {
		return fmt.Sprintf("%d.a%d.%d", step, ack, excerpt)
	}
	return fmt.Sprintf("%d.%d", step, excerpt)
}

// pagePlaces holds what windows report of where the Reviewer is, beside the
// stop the review itself holds, for each review: the screen a window shows, the
// review's cursor and its reading aids. A review never reported is on
// ScreenReview with no cursor and no reading aids.
type pagePlaces struct {
	mu sync.Mutex
	of map[string]pagePlace
}

type pagePlace struct {
	screen Screen
	// list is what the Comment List shows, while every window shows it.
	list *ListWire
	// checkedFrom is the screen the Hand Off check was opened from, which
	// leaving it goes back to.
	checkedFrom Screen
	cursor      *ReviewCursorWire
	reading     *ReadingWire
	// moves counts the changes to the screen, the cursor and the reading
	// aids.
	moves int
}

func (p *pagePlaces) get(reviewID string) pagePlace {
	p.mu.Lock()
	defer p.mu.Unlock()
	if place, ok := p.of[reviewID]; ok {
		return place
	}
	return pagePlace{screen: ScreenReview}
}

// update changes what is held for a review.
func (p *pagePlaces) update(reviewID string, change func(*pagePlace)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.of == nil {
		p.of = map[string]pagePlace{}
	}
	place, ok := p.of[reviewID]
	if !ok {
		place.screen = ScreenReview
	}
	change(&place)
	p.of[reviewID] = place
}

// move changes the review's screen, cursor or reading aids, and answers how
// many such changes it has had.
func (p *pagePlaces) move(reviewID string, change func(*pagePlace)) int {
	moves := 0
	p.update(reviewID, func(place *pagePlace) {
		change(place)
		place.moves++
		moves = place.moves
	})
	return moves
}

// forget lets go of what is held for a review dbn has let go of.
func (p *pagePlaces) forget(reviewID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.of, reviewID)
}

// readReport reads a TUI's report, answering one that cannot be read or makes
// no sense as every report is answered: 400, saying what was wrong. It reports
// whether the report is good.
func readReport(w http.ResponseWriter, r *http.Request, what string, report interface{ check() error }) bool {
	err := json.NewDecoder(r.Body).Decode(report)
	if err == nil {
		err = report.check()
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("bad %s report: %v", what, err), http.StatusBadRequest)
		return false
	}
	return true
}

// reportScreen takes a TUI's report of which screen it shows for a review,
// which every window shows too where it is one they share, and redraws the
// review's pages.
func (d *Daemon) reportScreen(session *review.Session, w http.ResponseWriter, r *http.Request) {
	var report ScreenWire
	if !readReport(w, r, "screen", &report) {
		return
	}
	d.acting.Lock()
	defer d.acting.Unlock()
	answerMoves(w, d.showScreen(session.ReviewID(), report))
}

// browserRoutes adds the Browser App's routes to the daemon's mux.
func (d *Daemon) browserRoutes(mux *routes) {
	// Each page loaded is given an id, which it names itself by for its
	// draft (browsercomposer.go).
	mux.HandleFunc("GET /reviews/{review}/page", d.onReview(func(session *review.Session, w http.ResponseWriter, _ *http.Request) {
		d.servePage(w, "page", d.pageOf(session, d.windows.newPage(session.ReviewID()), false))
	}))
	// The page says whether it wraps its code lines (?wrap=on), which dbn
	// holds nothing of.
	mux.HandleFunc("GET /reviews/{review}/page/stop", d.onReview(func(session *review.Session, w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		d.servePage(w, "stop", d.pageOf(session, query.Get("page"), query.Get("wrap") == "on").Stop)
	}))
	mux.HandleFunc("GET /reviews/{review}/page/events", d.onReview(d.serveEvents))
	mux.HandleFunc("GET /reviews/{review}/page/image/{file...}", d.onReview(d.serveImage))
	mux.HandleFunc("POST /reviews/{review}/screen", d.onReview(d.reportScreen))
	mux.HandleFunc("POST /reviews/{review}/cursor", d.onReview(d.reportCursor))
	mux.HandleFunc("POST /reviews/{review}/reading", d.onReview(d.reportReading))
	mux.HandleFunc("POST /reviews/{review}/draft", d.onReview(d.reportDraft))
	mux.HandleFunc("POST /reviews/{review}/page/action", d.onReview(d.serveAction))
	d.diagramRoutes(mux)
}

// pageOf reads what a page draws, under the lock, from the view the TUI is
// sent and the reading aids dbn holds, with the keybar of what the page offers
// where the review's cursor is, and what its dock holds. wrapped is whether
// the page wraps its code lines, which is the page's own and only names the
// keybar's w. It does not mark the review opened: a review is opened in the
// TUI, never from the page.
func (d *Daemon) pageOf(session *review.Session, page string, wrapped bool) pageData {
	var view ViewWire
	label := ""
	var images documentImages
	var held cursor.Cursor
	var aids readingAids
	onStep, commentHere := false, false
	_ = d.locked(func() error {
		view = toViewWire(session.View())
		label = session.Label()
		images = imagesOf(session)
		held, onStep = d.heldCursor(session, view)
		commentHere = onStep && held.OnCode() && len(commentsAt(session, view, held)) > 0
		aids = d.heldReading(session, view)
		return nil
	})
	place := d.places.get(session.ReviewID())
	ctx := pageContext{images: images, screen: place.screen, expanded: aids.expanded, source: aids.Source}
	// The Hand Off check takes over the dock, over the screen it was opened
	// from.
	if place.screen == ScreenHandOffCheck {
		ctx.screen = place.checkedFrom
	}
	if place.cursor != nil {
		ctx.lit = []string{place.cursor.place()}
	}
	// A selection is lit whole, as the TUI draws it, and on a Step no window
	// has reported a cursor on yet, the cursor is shown where it is: on the
	// Step's first stop.
	reported := place.cursor != nil && place.cursor.Step == view.Position
	if onStep && (held.Selecting() || !reported) {
		ctx.lit = litPlaces(view.Position, held)
	}
	screen, ok := screenOf(view, place.screen)
	if !ok {
		return newPageData(label, page, view, ctx)
	}
	window, _ := d.windows.page(session.ReviewID(), page)
	questions, chosen, choosing := d.choice(session, page)
	offered, reRaiseAt, reRaising := d.reRaiseOffer(session, page)
	if list, ok := d.theList(session); ok && screen == present.ScreenList {
		_ = d.locked(func() error {
			ctx.list = newListData(session, view, list)
			return nil
		})
	}
	switch {
	case window.composer != nil:
		open := window.composer
		ctx.keybar, ctx.keys, ctx.lit = composerKeybar(), composerKeys, open.places
		ctx.composer = &composerData{
			Heading: open.heading, Quote: open.quote, Text: open.text,
			Answer: open.question != nil, Deletes: open.comment > 0,
		}
	case choosing:
		actions := actionContext(view, present.ScreenQuestions, held, onStep, commentHere)
		actions.WrapAll = wrapped
		ctx.keybar, ctx.keys = newKeybarData(actions), pageKeys(actions)
		ctx.choice = &choiceData{}
		for i, question := range questions {
			ctx.choice.Questions = append(ctx.choice.Questions, choiceItem{
				ID: question.ID, Text: question.Text, Answer: question.Answer,
				CarriedOver: question.CarriedOver, Chosen: i == chosen,
			})
		}
	case reRaising:
		actions := actionContext(view, present.ScreenReRaise, held, onStep, commentHere)
		ctx.keybar, ctx.keys = newKeybarData(actions), pageKeys(actions)
		ctx.reRaise = newReRaiseData(offered, reRaiseAt)
	case screen == present.ScreenHandOffCheck:
		actions := actionContext(view, screen, held, onStep, commentHere)
		ctx.keybar, ctx.keys = newKeybarData(actions), pageKeys(actions)
		items, at, _ := d.checked(session, page)
		ctx.check = newCheckData(items, at)
	default:
		actions := actionContext(view, screen, held, onStep, commentHere)
		actions.WrapAll = wrapped
		ctx.keybar, ctx.keys = newKeybarData(actions), pageKeys(actions)
		if screen == present.ScreenStep && ctx.list == nil && onStep && !view.Finished {
			ctx.commentPlaces = commentPlaces(view.Position, held)
		}
	}
	// A y/n takes over the keybar, over the composer, the choice or the list
	// it asks of.
	if asked := window.confirming; asked != nil {
		actions := actionContext(view, present.ScreenConfirm, held, onStep, commentHere)
		ctx.keybar, ctx.keys = newKeybarData(actions), pageKeys(actions)
		ctx.keybar.Prompt = asked.prompt
		if ctx.composer != nil {
			ctx.composer.Asking = true
		}
	}
	return newPageData(label, page, view, ctx)
}

// pagePolicy is the Content-Security-Policy the page is served with: nothing
// runs or is styled but the page's own script and style, inlined and allowed
// by their hashes; images, the stop and the change stream come from dbn only;
// and nothing else is loaded, framed or posted anywhere.
//
// Two allowances are for Mermaid diagrams (browserdiagram.go): the page frames
// dbn's own diagrams frame, which draws them, and shows each drawing as an
// image it makes from what the frame hands back (a blob: URL). Neither lets
// the page run a script or apply a style of anything but its own.
var pagePolicy = "default-src 'none'; " +
	"script-src " + inlineHash(string(pageScript)) + "; " +
	"style-src " + inlineHash(string(pageStyle)) + "; " +
	"img-src 'self' blob:; connect-src 'self'; frame-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// inlineHash is how a Content-Security-Policy names an inline script or style
// it allows.
func inlineHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// servePage renders one of the page's templates. It renders into a buffer
// first so a failure is an error page rather than half a page.
func (d *Daemon) servePage(w http.ResponseWriter, name string, data any) {
	var out bytes.Buffer
	if err := pageTemplates.ExecuteTemplate(&out, name, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", pagePolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = out.WriteTo(w)
}

// serveEvents is a review's change stream: an event each time what its page
// draws may have changed, for as long as the page stays open or the daemon
// keeps serving.
func (d *Daemon) serveEvents(session *review.Session, w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported", http.StatusInternalServerError)
		return
	}
	// Subscribed before anything is written, so an event published once the
	// page has its answer is never missed.
	events, unsubscribe := d.pages.subscribe(session.ReviewID())
	defer unsubscribe()
	// A page whose every stream drops has closed, or lost dbn, and holds no
	// draft dbn can still save.
	if page := r.URL.Query().Get("page"); page != "" {
		d.windows.openStream(session.ReviewID(), page)
		defer func() {
			d.windows.closeStream(session.ReviewID(), page)
			d.changed(session.ReviewID())
		}()
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, ": following\n\n")
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-d.quit:
			return
		case event := <-events:
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.name, event.data)
			flusher.Flush()
		}
	}
}
