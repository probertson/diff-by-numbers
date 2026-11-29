package daemon_test

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/probertson/diff-by-numbers/internal/daemon"
	"github.com/probertson/diff-by-numbers/internal/present"
)

func TestHandingOffFromThePageReachesTheAgent(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	answered := make(chan struct{})
	go func() {
		pollOnce(t, server.URL, reviewID)
		close(answered)
	}()
	time.Sleep(100 * time.Millisecond) // the wait is open before the Hand Off

	pageWrites(t, server.URL, reviewID, page, present.HandOff, "")

	select {
	case <-answered:
	case <-time.After(2 * time.Second):
		t.Fatal("expected the Hand Off to end the agent's wait")
	}
	if handed := fetchResults(t, server.URL, reviewID); !strings.Contains(handed.Message, "handed off") {
		t.Errorf("expected fetch_results to say the Reviewer handed off, got: %s", handed.Message)
	}
}

func TestTheCheckWarnsOfADraftInAnotherWindowUntilItCloses(t *testing.T) {
	// Each opens a draft in another window, answering the window, and closes
	// it again.
	tuiOpens := func(t *testing.T, baseURL, reviewID string) string {
		httpPostJSON(t, reviewURL(baseURL, reviewID)+"/draft", daemon.DraftReportWire{Window: "WINDOW-tui", Open: true})
		return "WINDOW-tui"
	}
	pageOpens := func(t *testing.T, baseURL, reviewID string) string {
		other := openPage(t, baseURL, reviewID)
		pageWrites(t, baseURL, reviewID, other, present.Comment, "")
		return other
	}
	for _, tc := range []struct {
		name  string
		open  func(t *testing.T, baseURL, reviewID string) string
		close func(t *testing.T, baseURL, reviewID, window string)
		where string
	}{
		{
			"a TUI window's, closed", tuiOpens,
			func(t *testing.T, baseURL, reviewID, window string) {
				httpPostJSON(t, reviewURL(baseURL, reviewID)+"/draft", daemon.DraftReportWire{Window: window})
			},
			"a TUI window",
		},
		{
			"another page's, saved", pageOpens,
			func(t *testing.T, baseURL, reviewID, window string) {
				pageWrites(t, baseURL, reviewID, window, present.Save, "NOTE-saved")
			},
			"another browser page",
		},
		{
			"another page's, canceled", pageOpens,
			func(t *testing.T, baseURL, reviewID, window string) {
				pageWrites(t, baseURL, reviewID, window, present.Cancel, "")
			},
			"another browser page",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(daemon.New().Handler())
			defer server.Close()
			reviewID := onTheEditedGuard(t, server.URL)
			page := openPage(t, server.URL, reviewID)
			window := tc.open(t, server.URL, reviewID)

			pageWrites(t, server.URL, reviewID, page, present.HandOff, "")

			out := pageStop(t, server.URL, reviewID, page)
			if !strings.Contains(out, "A draft is open in another window") || !strings.Contains(out, tc.where) {
				t.Errorf("expected the check to warn of the draft in %s, got:\n%s", tc.where, out)
			}
			tc.close(t, server.URL, reviewID, window)
			if out := pageStop(t, server.URL, reviewID, page); strings.Contains(out, "A draft is open in another window") {
				t.Errorf("expected the warning gone once the draft closed, got:\n%s", out)
			}
		})
	}
}

func TestLeavingTheCheckGoesBackToTheConclusionScreen(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID, page := askingPage(t, server.URL)
	pageWrites(t, server.URL, reviewID, page, present.Advance, "")
	pageWrites(t, server.URL, reviewID, page, present.Advance, "")
	if screen := sharedScreen(t, server.URL, reviewID); screen != daemon.ScreenConclusion {
		t.Fatalf("expected the conclusion screen past the last Step, got %q", screen)
	}
	pageWrites(t, server.URL, reviewID, page, present.HandOff, "")

	pageWrites(t, server.URL, reviewID, page, present.CloseCheck, "")

	if screen := sharedScreen(t, server.URL, reviewID); screen != daemon.ScreenConclusion {
		t.Errorf("expected Back to return every window to the conclusion screen, got %q", screen)
	}
	if fetchResults(t, server.URL, reviewID).Finished {
		t.Error("expected Back not to hand off")
	}
}

func TestTheConclusionScreenSaysWhatGoesToTheAgent(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	page := openPage(t, server.URL, reviewID)
	pageWrites(t, server.URL, reviewID, page, present.Comment, "")
	pageWrites(t, server.URL, reviewID, page, present.Save, "NOTE-raised")

	pageWrites(t, server.URL, reviewID, page, present.Advance, "")

	out := pageStop(t, server.URL, reviewID, page)
	for _, want := range []string{"1 Comment for your agent", "Press h to hand off to your agent."} {
		if !strings.Contains(out, want) {
			t.Errorf("expected the conclusion screen to hold %q, got:\n%s", want, out)
		}
	}
	if _, persistent := keybarOf(t, out); !slices.Contains(persistent, "h hand off") || !slices.Contains(persistent, "← back") {
		t.Errorf("expected the conclusion screen's keybar to offer h and ←, got %q", persistent)
	}
}

func TestGoToItGoesToTheStepThatAsked(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID, page := askingPage(t, server.URL)
	pageWrites(t, server.URL, reviewID, page, present.Advance, "")
	pageWrites(t, server.URL, reviewID, page, present.HandOff, "")

	pageWrites(t, server.URL, reviewID, page, present.GoToQuestion, "")

	view := polledView(t, server.URL, reviewID)
	if view.Screen != nil || view.Position != 1 {
		t.Errorf("expected every window back reviewing at Step 1, got screen %+v at %d", view.Screen, view.Position)
	}
}

func TestHandingOffAnywayHandsOffAndRResumes(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID, page := askingPage(t, server.URL)
	pageWrites(t, server.URL, reviewID, page, present.HandOff, "")

	pageWrites(t, server.URL, reviewID, page, present.HandOffAnyway, "")

	if !fetchResults(t, server.URL, reviewID).Finished {
		t.Fatal("expected the review handed off")
	}
	out := pageStop(t, server.URL, reviewID, page)
	if !strings.Contains(out, "Handed off to your agent") || !strings.Contains(out, `data-action="resume"`) {
		t.Errorf("expected the handed-off screen offering r to resume, got:\n%s", out)
	}
	pageWrites(t, server.URL, reviewID, page, present.Resume, "")
	view := polledView(t, server.URL, reviewID)
	if view.Finished || view.Screen != nil || view.Position != 1 {
		t.Errorf("expected the review resumed at Step 1, got finished %v, screen %+v at %d", view.Finished, view.Screen, view.Position)
	}
}

// askingPage is a Round asking QUESTION-unanswered on its first Step, moved
// onto it, with a page open on it.
func askingPage(t *testing.T, baseURL string) (reviewID, page string) {
	t.Helper()
	posted := postRound(t, baseURL, askingOnStep1(featureRepo(t), "QUESTION-unanswered"))
	httpPost(t, reviewURL(baseURL, posted.ReviewID)+"/advance")
	return posted.ReviewID, openPage(t, baseURL, posted.ReviewID)
}

// sharedScreen is the screen every window shows, as a window polling the
// review reads it, or ScreenReview where they share none.
func sharedScreen(t *testing.T, baseURL, reviewID string) daemon.Screen {
	t.Helper()
	if shown := polledView(t, baseURL, reviewID).Screen; shown != nil {
		return shown.Screen
	}
	return daemon.ScreenReview
}

func TestHandingOffWithAnUnansweredQuestionOpensTheCheckInEveryWindow(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID, page := askingPage(t, server.URL)
	other := openPage(t, server.URL, reviewID)

	pageWrites(t, server.URL, reviewID, page, present.HandOff, "")

	if screen := sharedScreen(t, server.URL, reviewID); screen != daemon.ScreenHandOffCheck {
		t.Errorf("expected every window shown the Hand Off check, got screen %q", screen)
	}
	if fetchResults(t, server.URL, reviewID).Finished {
		t.Error("expected the check to come before the Hand Off, not after it")
	}
	out := pageStop(t, server.URL, reviewID, other)
	for _, want := range []string{
		`<footer class="dock open">`, "Before you hand off", "QUESTION-unanswered",
		`data-action="close-check">Back`, `data-action="go-to-question">Go to it`, `data-action="hand-off-anyway">Hand off anyway`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected the check's stop to hold %q, got:\n%s", want, out)
		}
	}
}
