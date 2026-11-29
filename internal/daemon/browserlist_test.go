package daemon_test

import (
	"html"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/probertson/diff-by-numbers/internal/daemon"
	"github.com/probertson/diff-by-numbers/internal/present"
)

// raisedOnTheGuard raises a Comment from a page on the line the review's
// cursor rests on.
func raisedOnTheGuard(t *testing.T, baseURL, reviewID, page, note string) {
	t.Helper()
	pageWrites(t, baseURL, reviewID, page, present.Comment, "")
	pageWrites(t, baseURL, reviewID, page, present.Save, note)
}

func TestThePageOpensTheCommentListInEveryWindow(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page, other := openPage(t, server.URL, reviewID), openPage(t, server.URL, reviewID)
	pageActs(t, server.URL, reviewID, present.Down)
	raisedOnTheGuard(t, server.URL, reviewID, page, "NOTE-listed")

	pageWrites(t, server.URL, reviewID, page, present.List, "")

	shown := polledView(t, server.URL, reviewID).Screen
	if shown == nil || shown.Screen != daemon.ScreenList || shown.List == nil || shown.List.From != daemon.ScreenReview {
		t.Fatalf("expected every window shown the Comment List, opened from the review, got %+v", shown)
	}
	out := pageStop(t, server.URL, reviewID, other)
	for _, want := range []string{"1 Comment", "Step 1", "NOTE-listed", "the old guard"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected another page's list to hold %q, got:\n%s", want, out)
		}
	}
	if own, persistent := keybarOf(t, out); len(own) != 0 ||
		strings.Join(persistent, ", ") != "↑/↓ move, e edit, d withdraw, <esc> back" {
		t.Errorf("expected the list's keybar to read as the TUI's, got %q and %q", own, persistent)
	}
}

func TestThePageEditsAndWithdrawsTheCommentChosenOnTheList(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	raisedOnTheGuard(t, server.URL, reviewID, page, "NOTE-first")
	pageActs(t, server.URL, reviewID, present.Down)
	raisedOnTheGuard(t, server.URL, reviewID, page, "NOTE-second")
	pageWrites(t, server.URL, reviewID, page, present.List, "")

	pageWrites(t, server.URL, reviewID, page, present.Down, "")
	pageWrites(t, server.URL, reviewID, page, present.EditListed, "")
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-second-edited")
	edited := polledView(t, server.URL, reviewID).Comments
	pageWrites(t, server.URL, reviewID, page, present.WithdrawListed, "")
	pageWrites(t, server.URL, reviewID, page, present.Confirm, "")

	if len(edited) != 2 || edited[1].Note != "NOTE-second-edited" {
		t.Errorf("expected the second Comment edited, got %+v", edited)
	}
	view := polledView(t, server.URL, reviewID)
	if len(view.Comments) != 1 || view.Comments[0].Note != "NOTE-first" {
		t.Errorf("expected the second Comment withdrawn, leaving the first, got %+v", view.Comments)
	}
	if view.Screen == nil || view.Screen.Screen != daemon.ScreenList {
		t.Errorf("expected every window still on the Comment List after editing and withdrawing from it, got %+v", view.Screen)
	}
}

// promptOf is the y/n a stop's dock asks, or "" for none.
func promptOf(out string) string {
	asked := regexp.MustCompile(`<p class="prompt">(.*?)</p>`).FindStringSubmatch(out)
	if asked == nil {
		return ""
	}
	return html.UnescapeString(asked[1])
}

func TestWithdrawingFromTheListAsksFirst(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	raisedOnTheGuard(t, server.URL, reviewID, page, "NOTE-listed")
	pageWrites(t, server.URL, reviewID, page, present.List, "")

	pageWrites(t, server.URL, reviewID, page, present.WithdrawListed, "")

	if comments := polledView(t, server.URL, reviewID).Comments; len(comments) != 1 {
		t.Errorf("expected nothing withdrawn before the y/n is answered, got %+v", comments)
	}
	out := pageStop(t, server.URL, reviewID, page)
	if asked := promptOf(out); asked != "Delete this Comment? (y/n)" {
		t.Errorf("expected the dock to ask as the TUI does, got %q in:\n%s", asked, out)
	}
	if _, persistent := keybarOf(t, out); strings.Join(persistent, ", ") != "y yes, n no" {
		t.Errorf("expected the keybar to offer only the y/n's answers, got %q", persistent)
	}
}

func TestAnsweringNoKeepsTheCommentOnTheList(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	raisedOnTheGuard(t, server.URL, reviewID, page, "NOTE-listed")
	pageWrites(t, server.URL, reviewID, page, present.List, "")
	pageWrites(t, server.URL, reviewID, page, present.WithdrawListed, "")

	pageWrites(t, server.URL, reviewID, page, present.Decline, "")

	if comments := polledView(t, server.URL, reviewID).Comments; len(comments) != 1 {
		t.Errorf("expected the Comment kept, got %+v", comments)
	}
	out := pageStop(t, server.URL, reviewID, page)
	if asked := promptOf(out); asked != "" {
		t.Errorf("expected the y/n gone once answered, got %q", asked)
	}
	if _, persistent := keybarOf(t, out); strings.Join(persistent, ", ") != "↑/↓ move, e edit, d withdraw, <esc> back" {
		t.Errorf("expected the list's keybar back, got %q", persistent)
	}
}

func TestLeavingTheListFromThePageLeavesItInEveryWindow(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageWrites(t, server.URL, reviewID, page, present.List, "")
	before := polledView(t, server.URL, reviewID).Moves

	pageWrites(t, server.URL, reviewID, page, present.CloseList, "")

	view := polledView(t, server.URL, reviewID)
	if view.Screen != nil {
		t.Errorf("expected no window left on the Comment List, got %+v", view.Screen)
	}
	if view.Moves <= before {
		t.Errorf("expected leaving the list counted as a move, for windows to follow, got %d after %d", view.Moves, before)
	}
	if out := pageStop(t, server.URL, reviewID, page); !strings.Contains(out, "Rework the guard") {
		t.Errorf("expected the page back on the Step, got:\n%s", out)
	}
}

func TestTheListATUIOpensShowsOnThePage(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	raisedOnTheGuard(t, server.URL, reviewID, page, "NOTE-from-the-tui")

	report(t, server.URL, reviewID, "/screen", daemon.ScreenWire{Screen: daemon.ScreenList, List: &daemon.ListWire{From: daemon.ScreenReview}})

	if out := pageStop(t, server.URL, reviewID, page); !strings.Contains(out, "1 Comment") || !strings.Contains(out, "NOTE-from-the-tui") {
		t.Errorf("expected the page on the Comment List the TUI opened, got:\n%s", out)
	}
	report(t, server.URL, reviewID, "/screen", daemon.ScreenWire{Screen: daemon.ScreenReview})
	if out := pageStop(t, server.URL, reviewID, page); !strings.Contains(out, "Rework the guard") {
		t.Errorf("expected the page back on the Step once the TUI left the list, got:\n%s", out)
	}
}

// declinedOnce posts a Round, raises a Comment on it and hands it off, then
// posts a Revision Round declining that Comment, and answers the review.
func declinedOnce(t *testing.T, baseURL string) string {
	t.Helper()
	root := featureRepo(t)
	first := postRound(t, baseURL, minimalRound(root))
	review := reviewURL(baseURL, first.ReviewID)
	httpPost(t, review+"/goto/1")
	raiseComment(t, review, 0, 4, 4, "NOTE-asked")
	httpPost(t, review+"/finish")
	revision := minimalRound(root)
	delete(revision, "label")
	revision["revises"] = first.ReviewID
	revision["dispositions"] = []any{map[string]any{"comment_id": 1, "status": "declined", "response": "RESPONSE-declined"}}
	postRound(t, baseURL, revision)
	return first.ReviewID
}

func TestThePageReRaisesADeclinedComment(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := declinedOnce(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	if own, _ := keybarOf(t, pageStop(t, server.URL, reviewID, page)); !slices.Contains(own, "R re-raise a decline or answer") {
		t.Errorf("expected the Overview to offer R, got %q", own)
	}

	pageWrites(t, server.URL, reviewID, page, present.ReRaise, "")
	choosing := pageStop(t, server.URL, reviewID, page)
	pageWrites(t, server.URL, reviewID, page, present.ReRaiseChosen, "")
	writing := pageStop(t, server.URL, reviewID, page)
	pageWrites(t, server.URL, reviewID, page, present.Save, "")

	for _, want := range []string{"#1", "NOTE-asked", "agent declined:", "RESPONSE-declined", `<footer class="dock open">`} {
		if !strings.Contains(choosing, want) {
			t.Errorf("expected the choice of what to re-raise to hold %q, got:\n%s", want, choosing)
		}
	}
	if !strings.Contains(writing, "Re-raising #1") || !strings.Contains(writing, "NOTE-asked</textarea>") {
		t.Errorf("expected the composer open over the Comment's own wording, got:\n%s", writing)
	}
	comments := polledView(t, server.URL, reviewID).Comments
	if len(comments) != 1 || comments[0].ReRaisedFrom != 1 || comments[0].Note != "NOTE-asked" {
		t.Errorf("expected Comment 1 re-raised as it was worded, got %+v", comments)
	}
	if acted := pageWrites(t, server.URL, reviewID, page, present.ReRaise, ""); acted.Status != "every declined or answered Comment is already re-raised" {
		t.Errorf("expected nothing left to re-raise, got %q", acted.Status)
	}
}

func TestEditingWhereSeveralCommentsAreListsThem(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	raisedOnTheGuard(t, server.URL, reviewID, page, "NOTE-elsewhere")
	pageActs(t, server.URL, reviewID, present.Down)
	raisedOnTheGuard(t, server.URL, reviewID, page, "NOTE-one")
	raisedOnTheGuard(t, server.URL, reviewID, page, "NOTE-two")

	pageWrites(t, server.URL, reviewID, page, present.Edit, "")

	if shown := polledView(t, server.URL, reviewID).Screen; shown == nil || shown.Screen != daemon.ScreenList {
		t.Fatalf("expected every window on the Comment List, got %+v", shown)
	}
	out := pageStop(t, server.URL, reviewID, page)
	for _, want := range []string{"2 Comments on fetch.ts:2", "NOTE-one", "NOTE-two"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected the list narrowed to the line to hold %q, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "NOTE-elsewhere") {
		t.Errorf("expected a Comment on another line left out, got:\n%s", out)
	}
}

// A window follows the shared screen only from a view counting a move it has
// not heard of, so a new Round leaving the list counts as one.
func TestARevisionRoundLeavesTheCommentListAsAMove(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	root := featureRepo(t)
	reviewID := handedOffWithAComment(t, server.URL, root, "GOAL-first")
	listed := report(t, server.URL, reviewID, "/screen", daemon.ScreenWire{Screen: daemon.ScreenList, List: &daemon.ListWire{From: daemon.ScreenConclusion}})

	postRound(t, server.URL, revisionWithBrief(root, reviewID, map[string]any{"background": "renamed it"}))

	view := polledView(t, server.URL, reviewID)
	if view.Screen != nil {
		t.Errorf("expected the new Round to leave the Comment List, got %+v", view.Screen)
	}
	if view.Moves <= listed.Moves {
		t.Errorf("expected leaving the list counted as a move past %d, got %d", listed.Moves, view.Moves)
	}
}
