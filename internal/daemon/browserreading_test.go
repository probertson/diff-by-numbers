package daemon_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/probertson/diff-by-numbers/internal/daemon"
	"github.com/probertson/diff-by-numbers/internal/present"
)

// onAnAcknowledgedRewrite posts a Round whose one Step only acknowledges a
// file rewriting one line (old line 2 by new line 2), and moves onto it, the
// cursor on the Acknowledgement's stop.
func onAnAcknowledgedRewrite(t *testing.T, baseURL string) string {
	t.Helper()
	root := editedRepo(t)
	posted := postRound(t, baseURL, map[string]any{
		"label":        "LABEL-the-review",
		"brief":        map[string]any{"goal": "rework the guard", "background": "renamed it"},
		"repositories": []any{map[string]any{"root": root, "base": "main"}},
		"steps": []any{map[string]any{
			"name": "Mechanical", "explanation": "nothing to read",
			"acknowledgements": []any{map[string]any{
				"repository": root, "files": []any{"fetch.ts"}, "reason": "REASON-renamed",
			}},
		}},
	})
	httpPost(t, reviewURL(baseURL, posted.ReviewID)+"/advance")
	return posted.ReviewID
}

// acknowledgementOn is what a stop draws from its first Acknowledgement on,
// up to the keybar docked under it.
func acknowledgementOn(t *testing.T, out string) string {
	t.Helper()
	start := strings.Index(out, `<section class="acknowledgement">`)
	if start < 0 {
		t.Fatalf("expected the stop to draw an Acknowledgement, got:\n%s", out)
	}
	out = out[start:]
	if end := strings.Index(out, `<footer class="dock">`); end >= 0 {
		out = out[:end]
	}
	return out
}

// ackCodeAt names a line of the first Acknowledgement's expanded code.
func ackCodeAt(side string, line int) daemon.SpotWire {
	return daemon.SpotWire{Kind: "code", Acknowledgement: 0, Excerpt: 0, Side: side, Line: line}
}

func TestThePageExpandsAnAcknowledgementForEveryWindow(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onAnAcknowledgedRewrite(t, server.URL)

	pageActs(t, server.URL, reviewID, present.Expand)

	view := polledView(t, server.URL, reviewID)
	if view.Reading == nil || view.Reading.Step != 1 || !slices.Equal(view.Reading.Expanded, []int{0}) {
		t.Fatalf("expected every window to read the Acknowledgement expanded, got %+v", view.Reading)
	}
	if at, _ := heldAt(t, server.URL, reviewID); *at != ackCodeAt("old", 2) {
		t.Errorf("expected expanding to land on the first line of its code, old line 2, got %+v", *at)
	}
	ack := acknowledgementOn(t, stop(t, server.URL, reviewID))
	for _, want := range []string{"REASON-renamed", `data-side="old" data-line="2"`, `data-side="new" data-line="2"`} {
		if !strings.Contains(ack, want) {
			t.Errorf("expected the expanded Acknowledgement to show %q, got:\n%s", want, ack)
		}
	}
	if tag := openingTag(ack, `data-side="old" data-line="2"`); !isTheCursors(tag) {
		t.Errorf("expected the stop to mark the line of the expanded code the cursor rests on, got %q", tag)
	}
}

func TestThePagesCursorStopsInsideAnExpandedAcknowledgement(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onAnAcknowledgedRewrite(t, server.URL)

	pageActs(t, server.URL, reviewID, present.Expand, present.Down)

	if at, _ := heldAt(t, server.URL, reviewID); *at != ackCodeAt("new", 2) {
		t.Errorf("expected a move down the expanded code to rest on its new line 2, got %+v", *at)
	}
	ack := acknowledgementOn(t, stop(t, server.URL, reviewID))
	if tag := openingTag(ack, `data-side="new" data-line="2"`); !isTheCursors(tag) {
		t.Errorf("expected the stop to mark the line of the expanded code the cursor rests on, got %q in:\n%s", tag, ack)
	}
}

func TestThePageCollapsesAnAcknowledgementBackToItsStop(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onAnAcknowledgedRewrite(t, server.URL)

	pageActs(t, server.URL, reviewID, present.Expand, present.Down, present.Expand)

	if reading := polledView(t, server.URL, reviewID).Reading; reading == nil || len(reading.Expanded) != 0 {
		t.Errorf("expected every window to read the Acknowledgement collapsed, got %+v", reading)
	}
	if at, _ := heldAt(t, server.URL, reviewID); at.Kind != "stop" || at.Acknowledgement != 0 {
		t.Errorf("expected collapsing to return to the Acknowledgement's stop, got %+v", *at)
	}
	if ack := acknowledgementOn(t, stop(t, server.URL, reviewID)); strings.Contains(ack, "data-line=") {
		t.Errorf("expected the collapsed Acknowledgement to show no code, got:\n%s", ack)
	}
}

func TestThePageMarksTheCursorOnAnAcknowledgementsStop(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(server.Close) // after the stream closes: a cleanup, not a defer
	reviewID := onAnAcknowledgedRewrite(t, server.URL)
	pageActs(t, server.URL, reviewID, present.Expand)
	events := follow(t, server.URL, reviewID)

	pageActs(t, server.URL, reviewID, present.Up)

	place := ""
	for event := nextEventWithData(events); event.name != ""; event = nextEventWithData(events) {
		var moved struct {
			Place string `json:"place"`
		}
		if event.name == "cursor" && json.Unmarshal([]byte(event.data), &moved) == nil {
			place = moved.Place
		}
	}
	if place == "" {
		t.Fatal("expected a cursor event naming the place of the Acknowledgement's stop")
	}
	ack := acknowledgementOn(t, stop(t, server.URL, reviewID))
	if tag := openingTag(ack, `data-place="`+place+`"`); !strings.HasPrefix(tag, `<h2 class="file-header`) || !isTheCursors(tag) {
		t.Errorf("expected the Acknowledgement's heading marked as the cursor's, at %q, got %q in:\n%s", place, tag, ack)
	}
}

// onARevisionRound posts a Round, hands it off with a Comment, posts its
// Revision Round, which rewrites the line the first round added (line 4), and
// moves onto its Step, shaded since the first round: new lines 1 to 3, the
// first round's line 4, then new line 4.
func onARevisionRound(t *testing.T, baseURL string) string {
	t.Helper()
	root := featureRepo(t)
	walkthrough := map[string]any{
		"label":        "LABEL-the-review",
		"brief":        map[string]any{"goal": "x", "background": "y"},
		"repositories": []any{map[string]any{"root": root, "base": "main"}},
		"steps": []any{map[string]any{
			"name": "all", "explanation": "e",
			"excerpts":         []any{map[string]any{"file": "FILE-src/fetch.ts", "side": "new", "first_line": 1, "last_line": 4}},
			"acknowledgements": []any{map[string]any{"files": []any{"LOCKFILE"}, "reason": "generated"}},
		}},
	}
	first := postRound(t, baseURL, walkthrough)
	httpPost(t, reviewURL(baseURL, first.ReviewID)+"/goto/1")
	raiseComment(t, reviewURL(baseURL, first.ReviewID), 0, 4, 4, "rename this")
	httpPost(t, reviewURL(baseURL, first.ReviewID)+"/finish")
	if err := os.WriteFile(filepath.Join(root, "FILE-src/fetch.ts"), []byte("a\nb\nc\nREWRITTEN\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	walkthrough["dispositions"] = []any{map[string]any{"comment_id": 1, "status": "addressed"}}
	walkthrough["revises"] = first.ReviewID
	delete(walkthrough, "label")
	postRound(t, baseURL, walkthrough)
	httpPost(t, reviewURL(baseURL, first.ReviewID)+"/goto/1")
	return first.ReviewID
}

// progressOf is the bar a stop heads a Step with.
func progressOf(t *testing.T, out string) string {
	t.Helper()
	bar := regexp.MustCompile(`(?s)<div class="progress">.*?</div>`).FindString(out)
	if bar == "" {
		t.Fatalf("expected the stop to head its Step with a bar, got:\n%s", out)
	}
	return bar
}

func TestThePageSwitchesTheComparisonForEveryWindow(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onARevisionRound(t, server.URL)
	if bar := progressOf(t, stop(t, server.URL, reviewID)); !strings.Contains(bar, "changes since round 1") {
		t.Errorf("expected the Step's bar to say it is shaded since round 1, got %q", bar)
	}
	pageActs(t, server.URL, reviewID, present.Down, present.Down, present.Down, present.Down)

	pageActs(t, server.URL, reviewID, present.Compare)

	if view := polledView(t, server.URL, reviewID); view.SincePreviousRound {
		t.Errorf("expected every window to read all changes under review")
	}
	if at, _ := heldAt(t, server.URL, reviewID); *at != codeAt("new", 4) {
		t.Errorf("expected the cursor kept on new line 4, which both comparisons draw, got %+v", *at)
	}
	out := stop(t, server.URL, reviewID)
	if bar := progressOf(t, out); !strings.Contains(bar, "all changes under review") {
		t.Errorf("expected the Step's bar to say it shows all changes under review, got %q", bar)
	}
	if strings.Contains(out, `data-side="previous"`) {
		t.Errorf("expected no line of the first round drawn, got:\n%s", out)
	}
}

// aDocument is a Document of a heading and two paragraphs, the first on line 3.
const aDocument = "# Retry policy\n\n" +
	"Retries are capped at three.\n\n" +
	"Each waits twice as long.\n"

func TestThePageShowsDocumentsAsSourceForEveryWindow(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onANewDocument(t, server.URL, aDocument)

	pageActs(t, server.URL, reviewID, present.Down, present.Source)

	if reading := polledView(t, server.URL, reviewID).Reading; reading == nil || !reading.Source {
		t.Fatalf("expected every window to read the source view on, got %+v", reading)
	}
	if at, _ := heldAt(t, server.URL, reviewID); *at != codeAt("new", 3) {
		t.Errorf("expected the cursor kept on the paragraph's first line, new line 3, got %+v", *at)
	}
	out := stop(t, server.URL, reviewID)
	if strings.Contains(out, `<div class="document">`) {
		t.Errorf("expected the Document drawn as source, not formatted, got:\n%s", out)
	}
	if tag := openingTag(out, `data-side="new" data-line="3"`); !isTheCursors(tag) {
		t.Errorf("expected the stop to mark the source line the cursor rests on, got %q", tag)
	}
}

func TestThePageShowsDocumentsFormattedAgain(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onANewDocument(t, server.URL, aDocument)

	pageActs(t, server.URL, reviewID, present.Source, present.Down, present.Down, present.Source)

	view := polledView(t, server.URL, reviewID)
	if view.Reading == nil || view.Reading.Source {
		t.Fatalf("expected every window to read the source view off, got %+v", view.Reading)
	}
	if want := (daemon.CursorWire{Step: 1, Excerpt: 0, Block: 2}); view.Cursor == nil || view.Cursor.CursorWire != want {
		t.Errorf("expected the cursor on the block its line lies in, %+v, got %+v", want, view.Cursor)
	}
	if out := stop(t, server.URL, reviewID); !strings.Contains(out, `<div class="document">`) {
		t.Errorf("expected the Document drawn formatted, got:\n%s", out)
	}
}

// onTwoStepsOfANewDocument posts a Round of two Steps, each showing a part of
// aDocument, new: its heading and first paragraph, then its second
// paragraph. It moves onto the first, and answers the Round as posted too.
func onTwoStepsOfANewDocument(t *testing.T, baseURL string) (string, map[string]any) {
	t.Helper()
	root := repoWithANewFile(t, "spec.md", aDocument)
	part := func(first, last int) map[string]any {
		return map[string]any{
			"name": "PART", "explanation": "a part of it",
			"excerpts": []any{map[string]any{"repository": root, "file": "spec.md", "side": "new", "first_line": first, "last_line": last}},
		}
	}
	round := map[string]any{
		"label":        "LABEL-the-review",
		"brief":        map[string]any{"goal": "write the spec", "background": "none yet"},
		"repositories": []any{map[string]any{"root": root, "base": "main"}},
		"steps":        []any{part(1, 3), part(4, 5)},
	}
	posted := postRound(t, baseURL, round)
	httpPost(t, reviewURL(baseURL, posted.ReviewID)+"/advance")
	return posted.ReviewID, round
}

func TestTheSourceViewHoldsOnTheNextStep(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID, _ := onTwoStepsOfANewDocument(t, server.URL)
	pageActs(t, server.URL, reviewID, present.Source)

	pageActs(t, server.URL, reviewID, present.Advance)

	view := polledView(t, server.URL, reviewID)
	if view.Position != 2 {
		t.Fatalf("expected the review on Step 2, got %d", view.Position)
	}
	if view.Reading == nil || !view.Reading.Source {
		t.Errorf("expected every window to read the source view still on, got %+v", view.Reading)
	}
	if out := stop(t, server.URL, reviewID); strings.Contains(out, `<div class="document">`) {
		t.Errorf("expected Step 2's Document drawn as source, not formatted, got:\n%s", out)
	}
}
