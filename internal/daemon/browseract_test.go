package daemon_test

import (
	"bytes"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/probertson/diff-by-numbers/internal/daemon"
	"github.com/probertson/diff-by-numbers/internal/present"
)

// pageAct posts an action to the page's action route, as the page does, and
// reads dbn's answer and its status.
func pageAct(t *testing.T, baseURL, reviewID string, action daemon.ActionWire) (daemon.ActedWire, int) {
	t.Helper()
	body, _ := json.Marshal(action)
	response, err := http.Post(reviewURL(baseURL, reviewID)+"/page/action", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /page/action: %v", err)
	}
	defer response.Body.Close()
	var acted daemon.ActedWire
	if response.StatusCode == http.StatusOK {
		if err := json.NewDecoder(response.Body).Decode(&acted); err != nil {
			t.Fatalf("POST /page/action answered no action taken: %v", err)
		}
	}
	return acted, response.StatusCode
}

// pageActs posts each action, which must all be taken, and answers what dbn
// said to the last.
func pageActs(t *testing.T, baseURL, reviewID string, actions ...present.ActionID) daemon.ActedWire {
	t.Helper()
	var acted daemon.ActedWire
	for _, action := range actions {
		var status int
		acted, status = pageAct(t, baseURL, reviewID, daemon.ActionWire{Action: action})
		if status != http.StatusOK {
			t.Fatalf("expected %q taken, got %d", action, status)
		}
	}
	return acted
}

// heldAt is the row the review's cursor rests on, as a window polling it
// reads it, and the row its selection began at, if one is being made.
func heldAt(t *testing.T, baseURL, reviewID string) (at, anchor *daemon.SpotWire) {
	t.Helper()
	held := polledView(t, baseURL, reviewID).Cursor
	if held == nil || held.At == nil {
		t.Fatalf("expected the review to hold a cursor, got %+v", held)
	}
	return held.At, held.Anchor
}

// codeAt names a line of code in the Step's first Excerpt.
func codeAt(side string, line int) daemon.SpotWire {
	return daemon.SpotWire{Kind: "code", Acknowledgement: -1, Excerpt: 0, Side: side, Line: line}
}

func TestThePageMovesBetweenStopsForEveryWindow(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close) // after the stream closes: a cleanup, not a defer
	root := featureRepo(t)
	posted := postRound(t, server.URL, chapteredRound(root))
	events := follow(t, server.URL, posted.ReviewID)

	pageActs(t, server.URL, posted.ReviewID, present.Continue)

	if view := viewWire(t, server.URL, posted.ReviewID); view.ChapterIntro != 1 {
		t.Errorf("expected enter to go on to the Chapter's intro, got position %d intro %d", view.Position, view.ChapterIntro)
	}
	if got := nextEvent(events); got != "redraw" {
		t.Errorf("expected every page told of the move, got %q", got)
	}
	pageActs(t, server.URL, posted.ReviewID, present.Advance)
	if view := viewWire(t, server.URL, posted.ReviewID); view.Position != 1 || view.ChapterIntro != 0 {
		t.Errorf("expected → to go on to Step 1, got position %d intro %d", view.Position, view.ChapterIntro)
	}
	pageActs(t, server.URL, posted.ReviewID, present.Back)
	if view := viewWire(t, server.URL, posted.ReviewID); view.ChapterIntro != 1 {
		t.Errorf("expected ← to go back to the intro, got position %d intro %d", view.Position, view.ChapterIntro)
	}
	pageActs(t, server.URL, posted.ReviewID, present.Overview)
	if view := viewWire(t, server.URL, posted.ReviewID); view.Position != 0 || view.ChapterIntro != 0 {
		t.Errorf("expected g to go to the Overview, got position %d intro %d", view.Position, view.ChapterIntro)
	}
	if _, status := pageAct(t, server.URL, posted.ReviewID, daemon.ActionWire{Action: present.Chapter, Key: "1"}); status != http.StatusOK {
		t.Fatalf("expected 1 taken, got %d", status)
	}
	if view := viewWire(t, server.URL, posted.ReviewID); view.ChapterIntro != 1 {
		t.Errorf("expected 1 to go to the first Chapter's intro, got position %d intro %d", view.Position, view.ChapterIntro)
	}
}

func TestThePageMovesTheReviewsCursorAndTellsThePages(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close)
	reviewID := onTheEditedGuard(t, server.URL)
	events := follow(t, server.URL, reviewID)

	pageActs(t, server.URL, reviewID, present.Down, present.Down)

	if at, _ := heldAt(t, server.URL, reviewID); *at != codeAt("new", 2) {
		t.Errorf("expected two moves down from the first line to rest on new line 2, got %+v", *at)
	}
	nextEvent(events) // the first move's
	if event := nextEventWithData(events); event.name != "cursor" || !strings.Contains(event.data, `"side":"new","line":2`) {
		t.Errorf("expected the pages told where the cursor moved, got %+v", event)
	}
	if tag := openingTag(stop(t, server.URL, reviewID), `data-side="new" data-line="2"`); !isTheCursors(tag) {
		t.Errorf("expected the stop to mark the line the cursor rests on, got %q", tag)
	}
}

func TestThePageSelectsAsTheTUIDoes(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)

	pageActs(t, server.URL, reviewID, present.Down, present.Select, present.Down)

	at, anchor := heldAt(t, server.URL, reviewID)
	if *at != codeAt("new", 2) || anchor == nil || *anchor != codeAt("old", 2) {
		t.Errorf("expected a selection from old line 2 to new line 2, got %+v from %+v", *at, anchor)
	}
	pageActs(t, server.URL, reviewID, present.StopSelecting)
	if _, anchor := heldAt(t, server.URL, reviewID); anchor != nil {
		t.Errorf("expected esc to end the selection, got one begun at %+v", *anchor)
	}
	pageActs(t, server.URL, reviewID, present.ExtendUp)
	if at, anchor := heldAt(t, server.URL, reviewID); *at != codeAt("old", 2) || anchor == nil || *anchor != codeAt("new", 2) {
		t.Errorf("expected shift+up to select up from new line 2, got %+v from %+v", *at, anchor)
	}
}

func TestThePageAndTheTUIShareOneCursor(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	report(t, server.URL, reviewID, "/cursor", onNewLine(3))

	moved := pageActs(t, server.URL, reviewID, present.Up)

	if at, _ := heldAt(t, server.URL, reviewID); *at != codeAt("new", 2) {
		t.Errorf("expected up from where the TUI left the cursor, new line 3, to rest on new line 2, got %+v (%+v)", *at, moved)
	}
}

func TestThePageCopiesTheSelectionsAnchor(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)

	acted := pageActs(t, server.URL, reviewID, present.Down, present.ExtendDown, present.Copy)

	for _, want := range []string{"fetch.ts", "the old guard", "the new guard"} {
		if !strings.Contains(acted.Copy, want) {
			t.Errorf("expected the Anchor to copy to name %q, got:\n%s", want, acted.Copy)
		}
	}
	if acted.Status != "copied Anchor for 2 lines — paste it into your agent chat" {
		t.Errorf("expected the Reviewer told what was copied, got %q", acted.Status)
	}
	if _, anchor := heldAt(t, server.URL, reviewID); anchor != nil {
		t.Errorf("expected copying to end the selection, as in the TUI, got one begun at %+v", *anchor)
	}
}

// keybarOf is the hints of each row of the keybar a stop docks, the screen's
// own and the persistent row under it, each hint as it reads.
func keybarOf(t *testing.T, out string) (own, persistent []string) {
	t.Helper()
	rows := regexp.MustCompile(`(?s)<div class="keybar-row ([a-z]+)">(.*?)</div>`).FindAllStringSubmatch(out, -1)
	if len(rows) == 0 {
		t.Fatalf("expected the stop to dock a keybar, got:\n%s", out)
	}
	hint := regexp.MustCompile(`(?s)<span class="hint">(.*?)</span>`)
	tag := regexp.MustCompile(`<[^>]+>`)
	for _, row := range rows {
		var hints []string
		for _, h := range hint.FindAllStringSubmatch(row[2], -1) {
			hints = append(hints, html.UnescapeString(tag.ReplaceAllString(h[1], "")))
		}
		if row[1] == "own" {
			own = hints
		} else {
			persistent = hints
		}
	}
	return own, persistent
}

// The page leaves out the TUI's own hints (i inbox, p open in browser, q exit)
// and, until it takes them, those it does not offer yet.
func TestThePagesKeybarOnAStepReadsAsTheTUIs(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)

	own, persistent := keybarOf(t, stop(t, server.URL, reviewID))

	if want := []string{"↑/↓ move", "<space>/v select", "y copy", "c comment", "w wrap all lines"}; !slices.Equal(own, want) {
		t.Errorf("expected the Step's own hints %q, got %q", want, own)
	}
	if want := []string{"→ go to Step", "g Overview", "l list", "h hand off"}; !slices.Equal(persistent, want) {
		t.Errorf("expected the persistent hints %q, got %q", want, persistent)
	}
}

func TestThePagesKeybarWhileSelecting(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	pageActs(t, server.URL, reviewID, present.Select)

	own, _ := keybarOf(t, stop(t, server.URL, reviewID))

	if want := []string{"↑/↓ extend", "y copy", "c comment", "w wrap all lines", "<esc> stop selecting"}; !slices.Equal(own, want) {
		t.Errorf("expected the hints while selecting %q, got %q", want, own)
	}
}

func TestThePagesKeybarOnTheOverview(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	root := featureRepo(t)
	posted := postRound(t, server.URL, chapteredRound(root))

	own, persistent := keybarOf(t, stop(t, server.URL, posted.ReviewID))

	if want := []string{"enter begin", "↑/↓ scroll"}; !slices.Equal(own, want) {
		t.Errorf("expected the Overview's own hints %q, got %q", want, own)
	}
	if want := []string{"→ go to Step", "1 go to Chapter", "g Overview", "l list", "h hand off"}; !slices.Equal(persistent, want) {
		t.Errorf("expected the persistent hints %q, got %q", want, persistent)
	}
}

func TestThePageCannotTakeWhatItDoesNotOffer(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)

	for _, action := range []present.ActionID{present.Exit, present.Inbox, "no-such-action"} {
		_, status := pageAct(t, server.URL, reviewID, daemon.ActionWire{Action: action})

		if status != http.StatusBadRequest {
			t.Errorf("expected %q refused, got %d", action, status)
		}
	}
}

func TestTheActionRouteIsGuarded(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	request, err := http.NewRequest(http.MethodPost, reviewURL(server.URL, reviewID)+"/page/action",
		strings.NewReader(`{"action":"down"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Sec-Fetch-Site", "cross-site")

	status := statusOf(t, request)

	if status != http.StatusForbidden {
		t.Errorf("expected an action from another website refused, got %d", status)
	}
	if held := polledView(t, server.URL, reviewID).Cursor; held != nil {
		t.Errorf("expected the cursor left where it was, got %+v", held)
	}
}

func TestAnActionTooLargeToReadIsRefused(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")

	_, status := pageAct(t, server.URL, reviewID, daemon.ActionWire{
		Action: present.Save, Page: page, Text: strings.Repeat("x", 2<<20),
	})

	if status != http.StatusRequestEntityTooLarge {
		t.Errorf("expected an action over the limit refused as too large, got %d", status)
	}
	if comments := polledView(t, server.URL, reviewID).Comments; len(comments) != 0 {
		t.Errorf("expected nothing raised, got %d Comments", len(comments))
	}
}

func TestANewRoundKeepsTheSourceViewButLetsGoOfTheCursorAndExpansionsHeld(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	root := editedRepo(t)
	round := map[string]any{
		"label":        "LABEL-the-review",
		"brief":        map[string]any{"goal": "rework the guard", "background": "renamed it"},
		"repositories": []any{map[string]any{"root": root, "base": "main"}},
		"steps": []any{map[string]any{
			"name": "Rework the guard", "explanation": "one line became another",
			"excerpts": []any{map[string]any{
				"repository": root, "file": "fetch.ts", "side": "new", "first_line": 1, "last_line": 3,
			}},
		}},
	}
	posted := postRound(t, server.URL, round)
	httpPost(t, reviewURL(server.URL, posted.ReviewID)+"/advance")
	report(t, server.URL, posted.ReviewID, "/cursor", onNewLine(3))
	report(t, server.URL, posted.ReviewID, "/reading", daemon.ReadingWire{Step: 1, Expanded: []int{0}, Source: true})
	round["replaces"] = posted.ReviewID

	postRound(t, server.URL, round)

	view := polledView(t, server.URL, posted.ReviewID)
	if view.Cursor != nil {
		t.Errorf("expected the new Round to start with no cursor held, got %+v", view.Cursor)
	}
	if view.Reading == nil || !view.Reading.Source || len(view.Reading.Expanded) != 0 {
		t.Errorf("expected the new Round to keep the source view and no Acknowledgement expanded, got %+v", view.Reading)
	}
}

// A code block's fences are markup, not code, so the page's cursor passes
// over them as the TUI's does: a block of one line of code is one stop.
func TestThePagesCursorPassesOverACodeBlocksFences(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close)
	reviewID := onANewDocument(t, server.URL, "Start the proxy:\n\n```bash\nproxy --port 5470\n```\n\nIt can drop.\n")

	pageActs(t, server.URL, reviewID, present.Down)
	onCode, _ := heldAt(t, server.URL, reviewID)
	pageActs(t, server.URL, reviewID, present.Down)
	after, _ := heldAt(t, server.URL, reviewID)

	if *onCode != codeAt("new", 4) {
		t.Errorf("expected one move down to rest on the block's line of code, new line 4, got %+v", *onCode)
	}
	if after.Line != 7 {
		t.Errorf("expected the next move to leave the block for the paragraph on line 7, got %+v", *after)
	}
}

// A selection is drawn on the page, every row of it, as the TUI draws it: not
// only the row the cursor rests on.
func TestThePageMarksEveryRowOfASelection(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close)
	reviewID := onTheEditedGuard(t, server.URL)

	pageActs(t, server.URL, reviewID, present.Down, present.ExtendDown)
	out := stop(t, server.URL, reviewID)

	for _, row := range []string{`data-side="old" data-line="2"`, `data-side="new" data-line="2"`} {
		if tag := openingTag(out, row); !isTheCursors(tag) {
			t.Errorf("expected the selected row %s marked, got %q", row, tag)
		}
	}
}

// A Step the Reviewer has just come to shows its cursor at once, on the
// Step's first stop, as the TUI does: the rest is dimmed before any move.
func TestAStepJustComeToShowsTheCursorOnItsFirstStop(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close)
	reviewID := onTheEditedGuard(t, server.URL)

	out := stop(t, server.URL, reviewID)

	if tag := openingTag(out, `data-side="new" data-line="1"`); !isTheCursors(tag) {
		t.Errorf("expected the Step's first stop marked as the cursor's, got %q", tag)
	}
	if !strings.Contains(out, `class="stop following"`) {
		t.Errorf("expected the rest of the Step dimmed around the cursor, got:\n%s", out)
	}
}

// A move that grows a selection tells the pages every row it now covers, so
// they light the whole selection at once rather than only the cursor's row.
func TestAMoveWhileSelectingTellsThePagesTheWholeSelection(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close)
	reviewID := onTheEditedGuard(t, server.URL)
	pageActs(t, server.URL, reviewID, present.Down)
	events := follow(t, server.URL, reviewID)

	pageActs(t, server.URL, reviewID, present.ExtendDown)

	event := nextEventWithData(events)
	for _, place := range []string{`"1.0.old2"`, `"1.0.new2"`} {
		if event.name != "cursor" || !strings.Contains(event.data, place) {
			t.Errorf("expected the cursor event to name %s of the selection, got %+v", place, event)
		}
	}
}
