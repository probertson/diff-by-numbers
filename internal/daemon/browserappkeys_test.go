package daemon_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// onALongFile is a review on a Step showing a new file too long for the
// window, so that a key the page left to the browser would scroll it, with
// its page open in Chrome.
func onALongFile(t *testing.T) (server *httptest.Server, reviewID string, ctx context.Context) {
	t.Helper()
	server = pageServer(t)
	// After the server, so that the tab closes first: the server waits on the
	// change stream the page holds open.
	ctx = inChrome(t)
	var content strings.Builder
	for n := 1; n <= 120; n++ {
		fmt.Fprintf(&content, "line %d\n", n)
	}
	root := repoWithANewFile(t, "long.txt", content.String())
	posted := postRound(t, server.URL, map[string]any{
		"label":        "LABEL-the-review",
		"brief":        map[string]any{"goal": "add the file", "background": "none yet"},
		"repositories": []any{map[string]any{"root": root, "base": "main"}},
		"steps": []any{map[string]any{
			"name": "The file", "explanation": "all of it",
			// Longer than a Step's budget, so that it is longer than the window.
			"oversize_justification": "JUSTIFICATION-read-whole",
			"excerpts": []any{map[string]any{
				"repository": root, "file": "long.txt", "side": "new", "first_line": 1, "last_line": 120,
			}},
		}},
	})
	reviewID = posted.ReviewID
	httpPost(t, reviewURL(server.URL, reviewID)+"/advance")
	do(t, ctx, chromedp.Navigate(server.URL+daemon.PagePath(reviewID)))
	waitFor(t, ctx, `document.querySelector(".stop[data-keys]") !== null`)
	return server, reviewID, ctx
}

// eventually waits until the review's cursor, as a window polling it reads
// it, is as want says, and fails the test with the last one read if it never
// is.
func eventually(t *testing.T, baseURL, reviewID string, want func(*daemon.ReviewCursorWire) bool) {
	t.Helper()
	var held *daemon.ReviewCursorWire
	for deadline := time.Now().Add(budget); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if held = polledView(t, baseURL, reviewID).Cursor; want(held) {
			return
		}
	}
	t.Fatalf("the review's cursor never came to what was wanted; last %+v", held)
}

// onLine reports whether a cursor rests on a line of the new file, with a
// selection begun at another or none.
func onLine(line, begun int) func(*daemon.ReviewCursorWire) bool {
	return func(held *daemon.ReviewCursorWire) bool {
		if held == nil || held.At == nil || held.At.Line != line {
			return false
		}
		if begun == 0 {
			return held.Anchor == nil
		}
		return held.Anchor != nil && held.Anchor.Line == begun
	}
}

func TestThePageTakesTheArrowsAndSpaceWithoutScrolling(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)

	do(t, ctx, chromedp.KeyEvent(kb.ArrowDown))
	eventually(t, server.URL, reviewID, onLine(2, 0))
	do(t, ctx, chromedp.KeyEvent(" "), chromedp.KeyEvent(kb.ArrowDown, chromedp.KeyModifiers(chromedp.ModifierShift)))

	eventually(t, server.URL, reviewID, onLine(3, 2))
	if scrolled := eval[float64](t, ctx, "window.scrollY"); scrolled != 0 {
		t.Errorf("expected the keys the page takes not to scroll it, got scrolled to %v", scrolled)
	}
}

func TestThePageLeavesKeysThatMeanNothingThereToTheBrowser(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	// Heard after the page's own listener, so it sees what the page did.
	eval[bool](t, ctx, `(window.heard = [], window.addEventListener("keydown", function (e) {
		window.heard.push(e.key + (e.defaultPrevented ? " taken" : " left"));
	}), true)`)

	do(t, ctx, chromedp.KeyEvent("q"), chromedp.KeyEvent("c", chromedp.KeyModifiers(chromedp.ModifierCtrl)))

	if heard := eval[[]string](t, ctx, "window.heard"); strings.Join(heard, ", ") != "q left, c left" {
		t.Errorf("expected q and ctrl+c left to the browser, got %q", heard)
	}
	if view := polledView(t, server.URL, reviewID); view.Moves != 0 || view.Position != 1 {
		t.Errorf("expected nothing to happen to the review, got %d moves at position %d", view.Moves, view.Position)
	}
}

func TestAClickOnThePagesContentDoesNothing(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)

	do(t, ctx, chromedp.Click(chromedp.CSS(`.row[data-line="3"] .text`)))

	settle(t, ctx) // for a move the click must not have made
	if held := polledView(t, server.URL, reviewID).Cursor; held != nil {
		t.Errorf("expected a click on the content not to move the cursor, got %+v", held)
	}
}

func TestClickingAKeybarHintTakesItsAction(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)

	do(t, ctx, chromedp.Click(chromedp.CSS(`.dock [data-action="down"]`)))

	eventually(t, server.URL, reviewID, onLine(2, 0))
}

func TestWWrapsThePagesCodeLinesAndChangesNothingOfTheReview(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)

	do(t, ctx, chromedp.KeyEvent("w"))

	waitFor(t, ctx, `document.body.classList.contains("wrap-lines") && document.querySelector("[data-wrap-lines]").checked`)
	if view := polledView(t, server.URL, reviewID); view.Moves != 0 || view.Reading != nil || view.Cursor != nil {
		t.Errorf("expected wrapping to change nothing dbn holds, got %d moves, reading aids %+v and cursor %+v", view.Moves, view.Reading, view.Cursor)
	}
}

func TestTheWrapSwitchLeavesTheKeysToThePageWhileItHasFocus(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	eval[bool](t, ctx, `(document.querySelector("[data-wrap-lines]").focus(), true)`)

	do(t, ctx, chromedp.KeyEvent(kb.ArrowDown), chromedp.KeyEvent(" "))

	eventually(t, server.URL, reviewID, onLine(2, 2))
	if wrapped := eval[bool](t, ctx, `document.body.classList.contains("wrap-lines")`); wrapped {
		t.Error("expected space to be the page's, not the switch's")
	}
}

func TestThePageFollowsAMoveTheTUIReports(t *testing.T) {
	server, reviewID, ctx := onALongFile(t)
	moved := daemon.ReviewCursorWire{
		CursorWire: daemon.CursorWire{Step: 1, Excerpt: 0, Side: "new", Line: 5},
		At:         &daemon.SpotWire{Kind: "code", Acknowledgement: -1, Excerpt: 0, Side: "new", Line: 5},
	}
	lit := `document.querySelector('.row.cursor[data-line="5"]') !== null`

	// Reported until the page shows it, since the page may not be following
	// the change stream yet when the first report is made.
	for deadline := time.Now().Add(budget); !eval[bool](t, ctx, lit); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("expected the page to brighten the line the TUI's cursor moved to")
		}
		report(t, server.URL, reviewID, "/cursor", moved)
	}
}

func TestAPageLoadedWrappingNamesWForItBeforeItFollowsTheReview(t *testing.T) {
	_, _, ctx := onALongFile(t)
	do(t, ctx, chromedp.KeyEvent("w"))
	waitFor(t, ctx, `/wrap cursor line only/.test(document.querySelector(".dock").textContent)`)
	// Loaded again with no change stream, which would have the stop fetched
	// again on opening.
	noStream := cdppage.AddScriptToEvaluateOnNewDocumentParams{
		Source: `window.EventSource = function () { return { addEventListener: function () {} }; };`,
	}

	do(t, ctx, func(ctx context.Context, target *chromedp.Target) (chromedp.Void, error) {
		_, err := cdp.Call(ctx, target, cdppage.AddScriptToEvaluateOnNewDocument, noStream)
		return chromedp.Void{}, err
	}, chromedp.Reload())

	waitFor(t, ctx, `document.body.classList.contains("wrap-lines")`)
	waitFor(t, ctx, `/wrap cursor line only/.test(document.querySelector(".dock").textContent)`)
}

func TestWithoutWrapOnlyTheCursorsLineWraps(t *testing.T) {
	server := pageServer(t)
	ctx := inChrome(t)
	long := strings.Repeat("word ", 400)
	root := repoWithANewFile(t, "wide.txt", long+"\n"+long+"\n")
	posted := postRound(t, server.URL, map[string]any{
		"label":        "LABEL-the-review",
		"brief":        map[string]any{"goal": "add the file", "background": "none yet"},
		"repositories": []any{map[string]any{"root": root, "base": "main"}},
		"steps": []any{map[string]any{
			"name": "The file", "explanation": "all of it",
			"excerpts": []any{map[string]any{
				"repository": root, "file": "wide.txt", "side": "new", "first_line": 1, "last_line": 2,
			}},
		}},
	})
	httpPost(t, reviewURL(server.URL, posted.ReviewID)+"/advance")
	do(t, ctx, chromedp.Navigate(server.URL+daemon.PagePath(posted.ReviewID)))
	waitFor(t, ctx, `document.querySelector(".stop[data-keys]") !== null`)

	do(t, ctx, chromedp.KeyEvent(kb.ArrowDown))

	waitFor(t, ctx, `document.querySelector('.row.cursor[data-line="2"]') !== null`)
	height := func(line int) float64 {
		return eval[float64](t, ctx, fmt.Sprintf(`document.querySelector('.row[data-line="%d"]').getBoundingClientRect().height`, line))
	}
	if cursor, other := height(2), height(1); cursor <= other*2 {
		t.Errorf("expected the cursor's line wrapped and the other not, got heights %v and %v", cursor, other)
	}
}
