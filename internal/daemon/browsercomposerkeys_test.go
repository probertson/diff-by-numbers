package daemon_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// composerFocused holds once the page's composer is open and has the focus.
const composerFocused = `document.activeElement !== null && document.activeElement.matches("[data-composer]")`

// openComposer presses c in a page and waits for its composer to take the
// focus.
func openComposer(t *testing.T, ctx context.Context) {
	t.Helper()
	do(t, ctx, chromedp.KeyEvent("c"))
	waitFor(t, ctx, composerFocused)
}

// commentsBy waits until the review holds as many Comments as want, and
// answers them.
func commentsBy(t *testing.T, baseURL, reviewID string, want int) []daemon.CommentWire {
	t.Helper()
	var comments []daemon.CommentWire
	for deadline := time.Now().Add(budget); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if comments = polledView(t, baseURL, reviewID).Comments; len(comments) == want {
			return comments
		}
	}
	t.Fatalf("expected %d Comments, got %+v", want, comments)
	return nil
}

func TestCommentOpensTheComposerWithTheFocus(t *testing.T) {
	_, _, ctx := onALongFile(t)

	do(t, ctx, chromedp.KeyEvent("c"))

	waitFor(t, ctx, composerFocused)
}

func TestTheComposersEnterAddsALineAndCtrlEnterSaves(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	openComposer(t, ctx)

	do(t, ctx, chromedp.KeyEvent("NOTE-one"), chromedp.KeyEvent(kb.Enter), chromedp.KeyEvent("NOTE-two"),
		chromedp.KeyEvent(kb.Enter, chromedp.KeyModifiers(chromedp.ModifierCtrl)))

	if comments := commentsBy(t, server.URL, reviewID, 1); comments[0].Note != "NOTE-one\nNOTE-two" {
		t.Errorf("expected the Comment saved as typed, on two lines, got %q", comments[0].Note)
	}
	waitFor(t, ctx, `document.querySelector("[data-composer]") === null`)
}

func TestEscCancelsTheComposer(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	openComposer(t, ctx)

	do(t, ctx, chromedp.KeyEvent("NOTE-dropped"), chromedp.KeyEvent(kb.Escape))

	waitFor(t, ctx, `document.querySelector("[data-composer]") === null`)
	if view := polledView(t, server.URL, reviewID); len(view.Comments) != 0 || len(view.Drafts) != 0 {
		t.Errorf("expected nothing saved and no draft open, got %+v and %+v", view.Comments, view.Drafts)
	}
}

func TestKeysTypedInTheComposerDoNotMoveTheCursor(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	openComposer(t, ctx)
	before := polledView(t, server.URL, reviewID).Moves

	do(t, ctx, chromedp.KeyEvent("jjk v"), chromedp.KeyEvent(kb.ArrowDown))

	if text := eval[string](t, ctx, `document.querySelector("[data-composer]").value`); text != "jjk v" {
		t.Errorf("expected the keys typed into the composer, got %q", text)
	}
	// Canceling is an action taken after any the keys would have made.
	do(t, ctx, chromedp.KeyEvent(kb.Escape))
	waitFor(t, ctx, `document.querySelector("[data-composer]") === null`)
	if after := polledView(t, server.URL, reviewID).Moves; after != before {
		t.Errorf("expected keys typed in the composer to move nothing, got %d moves after %d", after, before)
	}
}

func TestARedrawLeavesWhatIsTypedInTheComposer(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	openComposer(t, ctx)
	do(t, ctx, chromedp.KeyEvent("NOTE-kept"))
	fetched := eval[float64](t, ctx, stopsFetched)

	report(t, server.URL, reviewID, "/cursor", onNewLine(9))
	httpPostJSON(t, reviewURL(server.URL, reviewID)+"/draft", daemon.DraftReportWire{Window: "WINDOW-tui", Open: true})

	// Both redraws, the cursor's and the draft's, fetch the stop.
	waitFor(t, ctx, fmt.Sprintf("%s >= %v", stopsFetched, fetched+2))
	if text := eval[string](t, ctx, `document.querySelector("[data-composer]").value`); text != "NOTE-kept" {
		t.Errorf("expected what was typed kept through a redraw, got %q", text)
	}
	if lit := eval[bool](t, ctx, `document.querySelector('.row.cursor[data-line="9"]') !== null`); lit {
		t.Error("expected the page to hold still, not follow the cursor elsewhere")
	}
}

func TestSavingADraftDbnClosedLetsGoOfItAndShowsWhatWasTyped(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	openComposer(t, ctx)
	do(t, ctx, chromedp.KeyEvent("NOTE-typed"))

	// The page loses dbn, which lets go of its draft.
	server.CloseClientConnections()
	draftsGone(t, server.URL, reviewID)
	do(t, ctx, chromedp.KeyEvent(kb.Enter, chromedp.KeyModifiers(chromedp.ModifierCtrl)))

	waitFor(t, ctx, `document.querySelector("[data-composer]") === null && document.querySelector(".stop[data-keys]") !== null`)
	waitFor(t, ctx, `document.querySelector("[data-status]").textContent.indexOf("NOTE-typed") >= 0`)
}

func TestADraggedSelectionIsNotWhatACommentIsOn(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	// As a drag would leave it: line 7's text selected in the browser.
	eval[bool](t, ctx, `(function () {
		var range = document.createRange();
		range.selectNodeContents(document.querySelector('.row[data-line="7"] .text'));
		window.getSelection().removeAllRanges();
		window.getSelection().addRange(range);
		return true;
	})()`)

	openComposer(t, ctx)
	do(t, ctx, chromedp.KeyEvent("NOTE-here"), chromedp.KeyEvent(kb.Enter, chromedp.KeyModifiers(chromedp.ModifierCtrl)))

	comments := commentsBy(t, server.URL, reviewID, 1)
	if got := comments[0].Segments; len(got) != 1 || got[0] != (daemon.SegmentWire{Side: "new", FirstLine: 1, LastLine: 1}) {
		t.Errorf("expected the Comment on line 1, where the cursor is, got %+v", got)
	}
}

// A long Agent Question is quoted whole above the Answer's text box: the dock
// grows to show it, and only a question taller than the room left scrolls,
// so nothing of it is cut off out of reach.
func TestALongQuestionIsQuotedWholeAboveItsAnswer(t *testing.T) {
	question := ""
	for i := 1; i <= 8; i++ {
		question += fmt.Sprintf("Line %d of a question long enough to need several lines to read. ", i)
	}
	_, _, ctx := onAReviewInChrome(t, func(baseURL string) string {
		return onAStepExplained(t, baseURL, "all of it", question)
	})

	do(t, ctx, chromedp.KeyEvent("a"))
	waitFor(t, ctx, composerFocused)

	waitFor(t, ctx, `(function () {
		var quote = document.querySelector(".composer-quote");
		return quote !== null && quote.scrollHeight <= quote.clientHeight + 1;
	})()`)
}
