package daemon_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// report posts a window's report to one of a review's routes, as a TUI does,
// and reads what dbn answers.
func report(t *testing.T, baseURL, reviewID, path string, body any) daemon.MovesWire {
	t.Helper()
	data, _ := json.Marshal(body)
	response, err := http.Post(reviewURL(baseURL, reviewID)+path, "application/json", bytes.NewReader(data))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(response.Body)
		t.Fatalf("POST %s answered %s: %s", path, response.Status, b)
	}
	var moves daemon.MovesWire
	if err := json.NewDecoder(response.Body).Decode(&moves); err != nil {
		t.Fatalf("POST %s answered no moves: %v", path, err)
	}
	return moves
}

// polledView is the review as a window polling it reads it.
func polledView(t *testing.T, baseURL, reviewID string) daemon.ViewWire {
	t.Helper()
	var view daemon.ViewWire
	if err := json.Unmarshal([]byte(get(t, reviewURL(baseURL, reviewID)+"/view")), &view); err != nil {
		t.Fatalf("could not read the view: %v", err)
	}
	return view
}

// onNewLine is a cursor on new line n of the Step's first Excerpt.
func onNewLine(n int) daemon.ReviewCursorWire {
	return daemon.ReviewCursorWire{
		CursorWire: daemon.CursorWire{Step: 1, Excerpt: 0, Side: "new", Line: n},
		At:         &daemon.SpotWire{Kind: "code", Acknowledgement: -1, Excerpt: 0, Side: "new", Line: n},
	}
}

func TestACursorOneWindowReportsIsTheOneEveryWindowReads(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	selecting := onNewLine(2)
	selecting.Anchor = &daemon.SpotWire{Kind: "code", Acknowledgement: -1, Excerpt: 0, Side: "old", Line: 2}

	report(t, server.URL, reviewID, "/cursor", selecting)

	got := polledView(t, server.URL, reviewID).Cursor
	if got == nil || got.At == nil || *got.At != *selecting.At {
		t.Fatalf("expected the view to carry the cursor on new line 2, got %+v", got)
	}
	if got.Anchor == nil || *got.Anchor != *selecting.Anchor {
		t.Errorf("expected the view to carry the selection begun on old line 2, got %+v", got.Anchor)
	}
}

func TestTheLastMoveReportedWinsAndAMoveWithoutASelectionClearsOne(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	selecting := onNewLine(2)
	selecting.Anchor = &daemon.SpotWire{Kind: "code", Acknowledgement: -1, Excerpt: 0, Side: "old", Line: 2}
	first := report(t, server.URL, reviewID, "/cursor", selecting)

	second := report(t, server.URL, reviewID, "/cursor", onNewLine(3))

	view := polledView(t, server.URL, reviewID)
	if view.Cursor == nil || view.Cursor.At == nil || view.Cursor.At.Line != 3 {
		t.Fatalf("expected the later move, to new line 3, held, got %+v", view.Cursor)
	}
	if view.Cursor.Anchor != nil {
		t.Errorf("expected the selection cleared by a move made without one, got %+v", view.Cursor.Anchor)
	}
	if second.Moves <= first.Moves || view.Moves != second.Moves {
		t.Errorf("expected each move counted and the view to carry the latest count, got %d then %d, view %d",
			first.Moves, second.Moves, view.Moves)
	}
}

func TestTheReadingAidsOneWindowReportsAreTheOnesEveryWindowReads(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)
	report(t, server.URL, reviewID, "/reading", daemon.ReadingWire{Step: 1, Expanded: []int{0}})

	moved := report(t, server.URL, reviewID, "/reading", daemon.ReadingWire{Step: 1, Source: true})

	view := polledView(t, server.URL, reviewID)
	if view.Reading == nil || !view.Reading.Source || len(view.Reading.Expanded) != 0 || view.Reading.Step != 1 {
		t.Errorf("expected the later report held: the source view on, nothing expanded, got %+v", view.Reading)
	}
	if view.Moves != moved.Moves {
		t.Errorf("expected a change to the reading aids counted as a move, got view %d, report %d", view.Moves, moved.Moves)
	}
}

func TestAReadingReportThatMakesNoSenseIsRefused(t *testing.T) {
	server := httptest.NewServer(daemon.New().Handler())
	defer server.Close()
	reviewID := onTheEditedGuard(t, server.URL)

	for _, body := range []string{`not json`, `{"step":0}`, `{"step":1,"expanded":[-1]}`} {
		response, err := http.Post(reviewURL(server.URL, reviewID)+"/reading", "application/json", bytes.NewReader([]byte(body)))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()

		if response.StatusCode != http.StatusBadRequest {
			t.Errorf("expected the reading report %s refused, got %s", body, response.Status)
		}
	}
}
