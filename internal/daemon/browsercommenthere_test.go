package daemon_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/probertson/diff-by-numbers/internal/daemon"
	"github.com/probertson/diff-by-numbers/internal/present"
)

// commentsHere posts the hover button's action from a page: a Comment on the
// one block or line at a place on the page.
func commentsHere(t *testing.T, baseURL, reviewID, page, place string) (daemon.ActedWire, int) {
	t.Helper()
	return pageAct(t, baseURL, reviewID, daemon.ActionWire{Action: present.Comment, Page: page, Place: place})
}

func TestTheHoverButtonCommentsOnItsOneLine(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	// A selection in progress elsewhere, which the button does not take.
	pageActs(t, server.URL, reviewID, present.Select, present.Down)

	if _, status := commentsHere(t, server.URL, reviewID, page, "1.0.new3"); status != http.StatusOK {
		t.Fatalf("expected the hover button's Comment taken, got %d", status)
	}

	if at, anchor := heldAt(t, server.URL, reviewID); at == nil || at.Side != "new" || at.Line != 3 || anchor != nil {
		t.Errorf("expected the cursor on new line 3 with nothing else selected, got %+v and %+v", at, anchor)
	}
	out := pageStop(t, server.URL, reviewID, page)
	for _, want := range []string{`<footer class="dock open">`, "New Comment · fetch.ts — after 3", "tail"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected the composer's stop to hold %q, got:\n%s", want, out)
		}
	}
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-here")
	comments := polledView(t, server.URL, reviewID).Comments
	if len(comments) != 1 || len(comments[0].Segments) != 1 ||
		comments[0].Segments[0] != (daemon.SegmentWire{Side: "new", FirstLine: 3, LastLine: 3}) {
		t.Errorf("expected one Comment on new line 3 alone, got %+v", comments)
	}
}

func TestTheHoverButtonCommentsOnItsOneBlock(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onANewDocument(t, server.URL, "# Retry policy\n\n"+
		"Retries are capped at three.\n\n"+
		"Each waits twice as long\nas the one before.\n")
	page := openPage(t, server.URL, reviewID)

	if _, status := commentsHere(t, server.URL, reviewID, page, "1.0.b3"); status != http.StatusOK {
		t.Fatalf("expected the hover button's Comment taken, got %d", status)
	}

	out := pageStop(t, server.URL, reviewID, page)
	if !strings.Contains(out, "New Comment · spec.md — after 5-6") {
		t.Errorf("expected the composer named for the block's lines, got:\n%s", out)
	}
	if tag := openingTag(out, `data-place="1.0.b3"`); !isTheCursors(tag) {
		t.Errorf("expected the block the composer is anchored to lit, got %q", tag)
	}
	if tag := openingTag(out, `data-place="1.0.b2"`); isTheCursors(tag) {
		t.Errorf("expected no other block lit, got %q", tag)
	}
}

func TestTheHoverButtonIsRefusedAPlaceNotOnTheStep(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)

	for _, place := range []string{"2.0.new1", "1.0.new9", "1.1.new1"} {
		if _, status := commentsHere(t, server.URL, reviewID, page, place); status != http.StatusBadRequest {
			t.Errorf("expected a Comment at %q refused, got %d", place, status)
		}
	}

	if view := polledView(t, server.URL, reviewID); len(view.Drafts) != 0 {
		t.Errorf("expected no composer opened, got %+v", view.Drafts)
	}
}

// commentButton is the page's hover button, as a script in it finds it.
const commentButton = `document.querySelector(".comment-here")`

// commentButtonShown holds once the hover button shows beside the element
// a selector finds.
func commentButtonShown(selector string) string {
	return `(function () {
		var button = ` + commentButton + `, at = document.querySelector('` + selector + `');
		if (button === null || at === null || button.hidden) {
			return false;
		}
		var b = button.getBoundingClientRect(), a = at.getBoundingClientRect();
		return b.left >= a.right - 1 && b.top < a.bottom && b.bottom > a.top;
	})()`
}

const commentButtonHidden = `(function () {
	var button = ` + commentButton + `;
	return button === null || button.hidden;
})()`

// centerOf is the middle of the element a selector finds, in the window.
func centerOf(t *testing.T, ctx context.Context, selector string) (x, y float64) {
	t.Helper()
	at := eval[[]float64](t, ctx, `(function () {
		var r = document.querySelector('`+selector+`').getBoundingClientRect();
		return [r.left + r.width / 2, r.top + r.height / 2];
	})()`)
	return at[0], at[1]
}

// hover moves the mouse to the middle of the element a selector finds.
func hover(t *testing.T, ctx context.Context, selector string) {
	t.Helper()
	x, y := centerOf(t, ctx, selector)
	do(t, ctx, chromedp.MouseEvent(chromedp.MouseMoved, x, y))
}

// onANewDocumentInChrome is a review on a Step showing a new Document whole,
// with its page open in Chrome.
func onANewDocumentInChrome(t *testing.T, document string) (server *httptest.Server, reviewID string, ctx context.Context) {
	t.Helper()
	server = httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close)
	// After the server, so that the tab closes first: the server waits on the
	// change stream the page holds open.
	ctx = inChrome(t)
	reviewID = onANewDocument(t, server.URL, document)
	do(t, ctx, chromedp.Navigate(server.URL+daemon.PagePath(reviewID)))
	waitFor(t, ctx, `document.querySelector(".stop[data-keys]") !== null`)
	return server, reviewID, ctx
}

func TestHoveringALineShowsItsCommentButtonUntilTheMouseLeaves(t *testing.T) {
	_, _, ctx := onALongFile(t)

	hover(t, ctx, `.row[data-line="3"] .text`)

	waitFor(t, ctx, commentButtonShown(`.row[data-line="3"]`))
	hover(t, ctx, `.step-header`)
	waitFor(t, ctx, commentButtonHidden)
}

func TestHoveringABlockShowsItsCommentButton(t *testing.T) {
	_, _, ctx := onANewDocumentInChrome(t, "# Retry policy\n\nRetries are capped at three.\n")

	hover(t, ctx, `[data-place="1.0.b2"]`)

	waitFor(t, ctx, commentButtonShown(`[data-place="1.0.b2"]`))
}

func TestClickingTheCommentButtonOpensTheComposerOnItsLine(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	hover(t, ctx, `.row[data-line="5"] .text`)
	waitFor(t, ctx, commentButtonShown(`.row[data-line="5"]`))

	x, y := centerOf(t, ctx, ".comment-here")
	do(t, ctx, chromedp.MouseEvent(chromedp.MouseMoved, x, y), chromedp.MouseClickXY(x, y))

	waitFor(t, ctx, composerFocused)
	do(t, ctx, chromedp.KeyEvent("NOTE-here"), chromedp.KeyEvent(kb.Enter, chromedp.KeyModifiers(chromedp.ModifierCtrl)))
	comments := commentsBy(t, server.URL, reviewID, 1)
	if got := comments[0].Segments; len(got) != 1 || got[0] != (daemon.SegmentWire{Side: "new", FirstLine: 5, LastLine: 5}) {
		t.Errorf("expected the Comment on line 5 alone, got %+v", got)
	}
}

func TestAClickBesideTheCommentButtonDoesNothing(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	hover(t, ctx, `.row[data-line="3"] .text`)
	waitFor(t, ctx, commentButtonShown(`.row[data-line="3"]`))

	x, y := centerOf(t, ctx, `.row[data-line="3"] .text`)
	do(t, ctx, chromedp.MouseClickXY(x, y))

	time.Sleep(300 * time.Millisecond) // for a move or composer the click must not have made
	if view := polledView(t, server.URL, reviewID); view.Cursor != nil || len(view.Drafts) != 0 {
		t.Errorf("expected a click on the content to do nothing, got %+v and %+v", view.Cursor, view.Drafts)
	}
}

// leftHeld is a mouse event made with the left button held down, as in a
// drag.
func leftHeld(p *input.DispatchMouseEventParams) { p.Buttons = 1 }

func TestADragAcrossABlockNeverPicksUpTheCommentButton(t *testing.T) {
	_, _, ctx := onANewDocumentInChrome(t, "# Retry policy\n\nRetries are capped at three.\n\nEach waits twice as long.\n")
	// The page draws the stop again on reaching dbn, which would end a
	// selection made before it.
	time.Sleep(300 * time.Millisecond)
	// From the start of the first block's text into the next, which the
	// button would show for.
	from := eval[[]float64](t, ctx, `(function () {
		var r = document.querySelector('[data-place="1.0.b2"]').getBoundingClientRect();
		return [r.left + 2, r.top + r.height / 2];
	})()`)
	to := eval[[]float64](t, ctx, `(function () {
		var r = document.querySelector('[data-place="1.0.b3"]').getBoundingClientRect();
		return [r.left + 40, r.top + r.height / 2];
	})()`)

	do(t, ctx,
		chromedp.MouseEvent(chromedp.MouseMoved, from[0], from[1]),
		chromedp.MouseEvent(chromedp.MousePressed, from[0], from[1], chromedp.ButtonLeft, chromedp.ClickCount(1)),
		chromedp.MouseEvent(chromedp.MouseMoved, to[0], to[1], chromedp.ButtonLeft, leftHeld))
	held := eval[bool](t, ctx, commentButtonHidden)
	do(t, ctx, chromedp.MouseEvent(chromedp.MouseReleased, to[0], to[1], chromedp.ButtonLeft, chromedp.ClickCount(1)))

	if !held {
		t.Error("expected no comment button shown while the mouse drags")
	}

	if text := eval[string](t, ctx, `window.getSelection().toString()`); !strings.Contains(text, "capped") {
		t.Fatalf("expected the drag to select the blocks' text, got %q", text)
	}
	if picked := eval[bool](t, ctx, `(function () {
		var button = `+commentButton+`;
		return button !== null && window.getSelection().containsNode(button, true);
	})()`); picked {
		t.Error("expected the drag's selection to leave out the comment button")
	}
	if text := eval[string](t, ctx, `window.getSelection().toString()`); strings.Contains(text, "+") {
		t.Errorf("expected no \"+\" in the dragged text, got %q", text)
	}
}

func TestTheHoverButtonCommentsOnALineOfAnExpandedAcknowledgement(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onAnAcknowledgedRewrite(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageActs(t, server.URL, reviewID, present.Expand)

	if _, status := commentsHere(t, server.URL, reviewID, page, "1.a1.0.new2"); status != http.StatusOK {
		t.Fatalf("expected the hover button's Comment taken, got %d", status)
	}

	if at, anchor := heldAt(t, server.URL, reviewID); at == nil || *at != ackCodeAt("new", 2) || anchor != nil {
		t.Errorf("expected the cursor on the expanded code's new line 2 with nothing else selected, got %+v and %+v", at, anchor)
	}
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-here")
	comments := polledView(t, server.URL, reviewID).Comments
	if len(comments) != 1 || len(comments[0].Segments) != 1 ||
		comments[0].Segments[0] != (daemon.SegmentWire{Side: "new", FirstLine: 2, LastLine: 2}) {
		t.Errorf("expected one Comment on new line 2 alone, got %+v", comments)
	}
}
