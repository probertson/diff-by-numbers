package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/probertson/diff-by-numbers/internal/daemon"
	"github.com/probertson/diff-by-numbers/internal/present"
)

// openPage loads a review's page, as a browser does, and answers the id dbn
// gave it.
func openPage(t *testing.T, baseURL, reviewID string) string {
	t.Helper()
	id := regexp.MustCompile(`data-page="([^"]+)"`).FindStringSubmatch(get(t, baseURL+daemon.PagePath(reviewID)))
	if id == nil {
		t.Fatal("expected the page to carry the id dbn gave it")
	}
	return id[1]
}

// pageWrites posts an action from a page, naming it, with the text it
// carries, if any, and fails the test unless it is taken.
func pageWrites(t *testing.T, baseURL, reviewID, page string, action present.ActionID, text string) daemon.ActedWire {
	t.Helper()
	acted, status := pageAct(t, baseURL, reviewID, daemon.ActionWire{Action: action, Page: page, Text: text})
	if status != http.StatusOK {
		t.Fatalf("expected %q taken, got %d", action, status)
	}
	return acted
}

func TestThePageRaisesACommentOnTheReviewsSelection(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageActs(t, server.URL, reviewID, present.Down, present.Select, present.Down)

	pageWrites(t, server.URL, reviewID, page, present.Comment, "")
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-the-guard")

	comments := polledView(t, server.URL, reviewID).Comments
	if len(comments) != 1 || comments[0].Note != "NOTE-the-guard" {
		t.Fatalf("expected one Comment with the note written, got %+v", comments)
	}
	if got := comments[0].Segments; len(got) != 2 || got[0] != (daemon.SegmentWire{Side: "old", FirstLine: 2, LastLine: 2}) ||
		got[1] != (daemon.SegmentWire{Side: "new", FirstLine: 2, LastLine: 2}) {
		t.Errorf("expected the Comment anchored to the selection, old line 2 to new line 2, got %+v", got)
	}
}

func TestAPagesDraftKeepsTheSelectionItBeganOn(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageActs(t, server.URL, reviewID, present.Down)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")

	report(t, server.URL, reviewID, "/cursor", onNewLine(3))
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-held")

	comments := polledView(t, server.URL, reviewID).Comments
	if len(comments) != 1 || len(comments[0].Segments) != 1 ||
		comments[0].Segments[0] != (daemon.SegmentWire{Side: "old", FirstLine: 2, LastLine: 2}) {
		t.Errorf("expected the Comment on old line 2, where its draft began, got %+v", comments)
	}
}

func TestThePageEditsAndDeletesTheCommentAtTheCursor(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-first")

	pageWrites(t, server.URL, reviewID, page, present.Edit, "")
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-second")

	if comments := polledView(t, server.URL, reviewID).Comments; len(comments) != 1 || comments[0].Note != "NOTE-second" {
		t.Fatalf("expected the Comment edited, got %+v", comments)
	}
	pageWrites(t, server.URL, reviewID, page, present.Edit, "")
	pageWrites(t, server.URL, reviewID, page, present.Delete, "")
	pageWrites(t, server.URL, reviewID, page, present.Confirm, "")
	view := polledView(t, server.URL, reviewID)
	if len(view.Comments) != 0 {
		t.Errorf("expected the Comment deleted, got %+v", view.Comments)
	}
	if len(view.Drafts) != 0 {
		t.Errorf("expected the composer closed once the Comment is deleted, got %+v", view.Drafts)
	}
}

func TestDeletingACommentAsksFirst(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-kept")
	pageWrites(t, server.URL, reviewID, page, present.Edit, "")

	pageWrites(t, server.URL, reviewID, page, present.Delete, "NOTE-typed")

	out := pageStop(t, server.URL, reviewID, page)
	if asked := promptOf(out); asked != "Delete this Comment? (y/n)" {
		t.Errorf("expected the dock to ask as the TUI does, got %q in:\n%s", asked, out)
	}
	if comments := polledView(t, server.URL, reviewID).Comments; len(comments) != 1 {
		t.Fatalf("expected the Comment kept until the y/n is answered, got %+v", comments)
	}
	pageWrites(t, server.URL, reviewID, page, present.Decline, "")
	out = pageStop(t, server.URL, reviewID, page)
	if !strings.Contains(out, "NOTE-typed</textarea>") || promptOf(out) != "" {
		t.Errorf("expected the composer back, with what was typed, once the y/n is answered no, got:\n%s", out)
	}
	if comments := polledView(t, server.URL, reviewID).Comments; len(comments) != 1 || comments[0].Note != "NOTE-kept" {
		t.Errorf("expected the Comment kept as it was, got %+v", comments)
	}
}

func TestSavingAnEditEndsTheSelection(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-first")
	pageActs(t, server.URL, reviewID, present.Select)
	pageWrites(t, server.URL, reviewID, page, present.Edit, "")

	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-second")

	if _, anchor := heldAt(t, server.URL, reviewID); anchor != nil {
		t.Errorf("expected the selection ended once the edit is saved, got one begun at %+v", anchor)
	}
}

func TestSavingAnAnswerEndsTheSelection(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	posted := postRound(t, server.URL, askingOnStep1(featureRepo(t), "QUESTION-the-one"))
	httpPost(t, reviewURL(server.URL, posted.ReviewID)+"/advance")
	page := openPage(t, server.URL, posted.ReviewID)
	pageActs(t, server.URL, posted.ReviewID, present.Select)
	pageWrites(t, server.URL, posted.ReviewID, page, present.Answer, "")

	pageWrites(t, server.URL, posted.ReviewID, page, present.Save, "ANSWER-the-one")

	if _, anchor := heldAt(t, server.URL, posted.ReviewID); anchor != nil {
		t.Errorf("expected the selection ended once the Answer is saved, got one begun at %+v", anchor)
	}
}

func TestCancellingTheComposerSavesNothing(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")

	pageWrites(t, server.URL, reviewID, page, present.Cancel, "")

	view := polledView(t, server.URL, reviewID)
	if len(view.Comments) != 0 {
		t.Errorf("expected nothing raised, got %+v", view.Comments)
	}
	if len(view.Drafts) != 0 {
		t.Errorf("expected no draft open once canceled, got %+v", view.Drafts)
	}
}

func TestThePageAnswersAndChangesAnAnswer(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	posted := postRound(t, server.URL, askingOnStep1(featureRepo(t), "QUESTION-the-one"))
	httpPost(t, reviewURL(server.URL, posted.ReviewID)+"/advance")
	page := openPage(t, server.URL, posted.ReviewID)
	pageWrites(t, server.URL, posted.ReviewID, page, present.Answer, "")
	pageWrites(t, server.URL, posted.ReviewID, page, present.Save, "ANSWER-first")

	pageWrites(t, server.URL, posted.ReviewID, page, present.Answer, "")
	pageWrites(t, server.URL, posted.ReviewID, page, present.Save, "ANSWER-second")

	if questions := polledView(t, server.URL, posted.ReviewID).Questions; len(questions) != 1 || questions[0].Answer != "ANSWER-second" {
		t.Errorf("expected the Answer changed, got %+v", questions)
	}
}

func TestAnsweringFromTheChoiceGoesBackToIt(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	posted := postRound(t, server.URL, askingOnStep1(featureRepo(t), "QUESTION-first", "QUESTION-second"))
	httpPost(t, reviewURL(server.URL, posted.ReviewID)+"/advance")
	page := openPage(t, server.URL, posted.ReviewID)
	pageWrites(t, server.URL, posted.ReviewID, page, present.Answer, "")
	pageWrites(t, server.URL, posted.ReviewID, page, present.AnswerChosen, "")

	pageWrites(t, server.URL, posted.ReviewID, page, present.Save, "ANSWER-first")

	out := pageStop(t, server.URL, posted.ReviewID, page)
	if !strings.Contains(out, "Answer an Agent Question") || strings.Contains(out, "data-composer") {
		t.Errorf("expected the choice of question shown again once the Answer is saved, got:\n%s", out)
	}
	if questions := polledView(t, server.URL, posted.ReviewID).Questions; questions[0].Answer != "ANSWER-first" {
		t.Errorf("expected the first question answered, got %+v", questions)
	}
}

func TestThePageWithdrawsACarriedOverQuestion(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	root := featureRepo(t)
	posted := postRound(t, server.URL, askingOnStep1(root, "QUESTION-kept", "QUESTION-dropped"))
	review := reviewURL(server.URL, posted.ReviewID)
	answer(t, review, 1, "ANSWER-kept")
	answer(t, review, 2, "ANSWER-dropped")
	replacement := minimalRound(root)
	replacement["replaces"] = posted.ReviewID
	postRound(t, server.URL, replacement)
	page := openPage(t, server.URL, posted.ReviewID)

	pageWrites(t, server.URL, posted.ReviewID, page, present.Answer, "")
	pageWrites(t, server.URL, posted.ReviewID, page, present.Down, "")
	pageWrites(t, server.URL, posted.ReviewID, page, present.WithdrawCarried, "")
	pageWrites(t, server.URL, posted.ReviewID, page, present.Confirm, "")

	questions := polledView(t, server.URL, posted.ReviewID).Questions
	if len(questions) != 1 || questions[0].Text != "QUESTION-kept" {
		t.Errorf("expected only the second question withdrawn, got %+v", questions)
	}
}

func TestWithdrawingACarriedOverQuestionAsksFirst(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	root := featureRepo(t)
	posted := postRound(t, server.URL, askingOnStep1(root, "QUESTION-kept"))
	answer(t, reviewURL(server.URL, posted.ReviewID), 1, "ANSWER-kept")
	replacement := minimalRound(root)
	replacement["replaces"] = posted.ReviewID
	postRound(t, server.URL, replacement)
	page := openPage(t, server.URL, posted.ReviewID)
	pageWrites(t, server.URL, posted.ReviewID, page, present.Answer, "")

	pageWrites(t, server.URL, posted.ReviewID, page, present.WithdrawCarried, "")

	out := pageStop(t, server.URL, posted.ReviewID, page)
	if asked := promptOf(out); asked != "Withdraw this carried-over question and its Answer? (y/n)" {
		t.Errorf("expected the dock to ask as the TUI does, got %q in:\n%s", asked, out)
	}
	if !strings.Contains(out, "QUESTION-kept") {
		t.Errorf("expected the question asked about still shown, got:\n%s", out)
	}
	pageWrites(t, server.URL, posted.ReviewID, page, present.Decline, "")
	if questions := polledView(t, server.URL, posted.ReviewID).Questions; len(questions) != 1 {
		t.Errorf("expected the question kept once the y/n is answered no, got %+v", questions)
	}
}

// httpPostJSON posts a body as JSON, as the TUI posts a report, and fails
// the test unless it is taken.
func httpPostJSON(t *testing.T, url string, body any) {
	t.Helper()
	data, _ := json.Marshal(body)
	response, err := http.Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("POST %s answered %s", url, response.Status)
	}
}

// pageStop is the stop a page fetches, drawn for that page.
func pageStop(t *testing.T, baseURL, reviewID, page string) string {
	t.Helper()
	return get(t, reviewURL(baseURL, reviewID)+"/page/stop?page="+page)
}

func TestTheComposerNamesItsPlaceAndQuotesIt(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageActs(t, server.URL, reviewID, present.Down)

	pageWrites(t, server.URL, reviewID, page, present.Comment, "")

	out := pageStop(t, server.URL, reviewID, page)
	for _, want := range []string{
		`<footer class="dock open">`, "New Comment · fetch.ts", "the old guard",
		`data-action="cancel">Cancel`, `data-action="save">Save`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected the composer's stop to hold %q, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Delete Comment") {
		t.Errorf("expected a new Comment to offer nothing to delete, got:\n%s", out)
	}
	if own, persistent := keybarOf(t, out); !slices.Equal(own, []string{"⌘/ctrl+enter save", "<esc> cancel", "enter new line"}) || len(persistent) != 0 {
		t.Errorf("expected the keybar to offer only save, cancel and new line, got %q and %q", own, persistent)
	}
	if tag := openingTag(out, `data-side="old" data-line="2"`); !isTheCursors(tag) {
		t.Errorf("expected the line the composer is anchored to lit, got %q", tag)
	}
}

func TestEditingOffersToDeleteTheComment(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-to-edit")

	pageWrites(t, server.URL, reviewID, page, present.Edit, "")

	out := pageStop(t, server.URL, reviewID, page)
	for _, want := range []string{"Editing #1 · fetch.ts", "Delete Comment", "NOTE-to-edit</textarea>"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected the edit's stop to hold %q, got:\n%s", want, out)
		}
	}
}

func TestOnlyThePageWritingHasItsComposerOpen(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	writing, other := openPage(t, server.URL, reviewID), openPage(t, server.URL, reviewID)

	pageWrites(t, server.URL, reviewID, writing, present.Comment, "")

	if out := pageStop(t, server.URL, reviewID, other); strings.Contains(out, "dock open") || strings.Contains(out, "data-composer") {
		t.Errorf("expected another page's dock to hold only its keybar, got:\n%s", out)
	}
	if drafts := polledView(t, server.URL, reviewID).Drafts; len(drafts) != 1 || drafts[0] != (daemon.DraftWire{Window: writing, Page: true}) {
		t.Errorf("expected the page writing listed with a draft open, got %+v", drafts)
	}
}

func TestATUIWindowsDraftIsListed(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)

	httpPostJSON(t, reviewURL(server.URL, reviewID)+"/draft", daemon.DraftReportWire{Window: "WINDOW-tui", Open: true})

	if drafts := polledView(t, server.URL, reviewID).Drafts; len(drafts) != 1 || drafts[0] != (daemon.DraftWire{Window: "WINDOW-tui"}) {
		t.Fatalf("expected the TUI window listed with a draft open, got %+v", drafts)
	}
	httpPostJSON(t, reviewURL(server.URL, reviewID)+"/draft", daemon.DraftReportWire{Window: "WINDOW-tui"})
	if drafts := polledView(t, server.URL, reviewID).Drafts; len(drafts) != 0 {
		t.Errorf("expected the draft gone once closed, got %+v", drafts)
	}
}

// A TUI window reports its draft again with each poll, so one that stops,
// killed with a note open, is not listed for ever.
func TestATUIWindowsDraftGoesOnceItStopsBeingReported(t *testing.T) {
	server := httptest.NewServer(daemon.New(daemon.WithDraftHold(100 * time.Millisecond)).Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)

	httpPostJSON(t, reviewURL(server.URL, reviewID)+"/draft", daemon.DraftReportWire{Window: "WINDOW-tui", Open: true})

	if drafts := polledView(t, server.URL, reviewID).Drafts; len(drafts) != 1 {
		t.Fatalf("expected the TUI window listed with a draft open, got %+v", drafts)
	}
	draftsGone(t, server.URL, reviewID)
}

// followAs opens a page's change stream, as the page does once it loads, and
// answers the function that closes it.
func followAs(t *testing.T, baseURL, reviewID, page string) func() {
	t.Helper()
	ctx, closeStream := context.WithCancel(context.Background())
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, reviewURL(baseURL, reviewID)+"/page/events?page="+page, nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		closeStream()
		t.Fatalf("GET /page/events: %v", err)
	}
	t.Cleanup(func() { response.Body.Close() })
	return closeStream
}

// draftsGone waits until the review lists no window with a draft open.
func draftsGone(t *testing.T, baseURL, reviewID string) {
	t.Helper()
	for deadline := time.Now().Add(budget); len(polledView(t, baseURL, reviewID).Drafts) > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("expected no draft listed")
		}
	}
}

func TestAStaleStreamClosingLeavesTheDraftOfAPageStillFollowing(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close)
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	closeStale := followAs(t, server.URL, reviewID, page)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")
	t.Cleanup(followAs(t, server.URL, reviewID, page))
	events := follow(t, server.URL, reviewID)

	closeStale()

	// The stale stream's closing tells the review's pages once it is done.
	if got := nextEvent(events); got != "redraw" {
		t.Fatalf("expected a redraw once the stale stream closed, got %q", got)
	}
	if drafts := polledView(t, server.URL, reviewID).Drafts; len(drafts) != 1 || drafts[0].Window != page {
		t.Errorf("expected the page still following to keep its draft, got %+v", drafts)
	}
}

func TestSavingADraftDbnClosedSaysSo(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close)
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	closeStream := followAs(t, server.URL, reviewID, page)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")
	closeStream()
	draftsGone(t, server.URL, reviewID)

	_, status := pageAct(t, server.URL, reviewID, daemon.ActionWire{Action: present.Save, Page: page, Text: "NOTE-late"})

	if status != http.StatusGone {
		t.Errorf("expected saving a closed draft answered as gone, got %d", status)
	}
}

func TestAPagesIDCannotBeGuessedFromAnothers(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)

	first, second := openPage(t, server.URL, reviewID), openPage(t, server.URL, reviewID)

	random := regexp.MustCompile(`^page-[0-9a-f]{32}$`)
	if !random.MatchString(first) || !random.MatchString(second) || first == second {
		t.Errorf("expected each page given 128 random bits of id, got %q and %q", first, second)
	}
}

func TestAPagesDraftGoesWhenItsChangeStreamCloses(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close)
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	ctx, closePage := context.WithCancel(context.Background())
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, reviewURL(server.URL, reviewID)+"/page/events?page="+page, nil)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET /page/events: %v", err)
	}
	defer response.Body.Close()
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")

	closePage()

	for deadline := time.Now().Add(2 * time.Second); len(polledView(t, server.URL, reviewID).Drafts) > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("expected the page's draft gone once its change stream closed")
		}
	}
}
