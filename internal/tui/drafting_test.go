package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// commentRecorder stands in for dbn, keeping each Comment the TUI raises.
type commentRecorder struct {
	raised []map[string]any
}

// draftingModel is review a1 open on Step 1 of two showing tallStep, its
// cursor on line 3, talking to a stand-in dbn that records the Comments it
// is sent, and recording the drafts it reports.
func draftingModel(t *testing.T) (model, *commentRecorder, *[]daemon.DraftReportWire) {
	t.Helper()
	rec := &commentRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/anchor"):
			w.Write([]byte("ANCHOR-line-3"))
		case strings.HasSuffix(r.URL.Path, "/comment"):
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			rec.raised = append(rec.raised, body)
		}
	}))
	t.Cleanup(server.Close)
	m, _ := followedModel(t, tallStep())
	m.client.base = server.URL
	m.view.StepCount = 2
	m.note = newNote(100)
	reports := &[]daemon.DraftReportWire{}
	m.window = "WINDOW-this"
	m.draftReport = func(reviewID string, report daemon.DraftReportWire) {
		if reviewID == "a1" {
			*reports = append(*reports, report)
		}
	}
	m = press(press(m, "down"), "down")
	return m, rec, reports
}

func key(m model, msg tea.KeyMsg) model {
	after, _ := m.Update(msg)
	return after.(model)
}

// movedElsewhere is the view a poll brings once another window has moved the
// review's cursor to line 12, and on to Step 2.
func movedElsewhere() (onLine12, onStep2 *daemon.ViewWire) {
	onLine12 = polled(tallStep(), 1)
	onLine12.StepCount = 2
	onLine12.Cursor = onLine(12)
	onStep2 = polled(tallStep(), 2)
	onStep2.StepCount, onStep2.Position = 2, 2
	return onLine12, onStep2
}

func TestAWindowWritingANoteHoldsStillWhenTheReviewMovesElsewhere(t *testing.T) {
	m, _, _ := draftingModel(t)
	m = press(press(m, "c"), "NOTE-draft")
	onLine12, onStep2 := movedElsewhere()

	m = catchUp(catchUp(m, onLine12), onStep2)

	if m.mode != modeNote || m.note.Value() != "NOTE-draft" {
		t.Fatalf("expected the note left open as written, got mode %d with %q", m.mode, m.note.Value())
	}
	if m.view.Position != 1 || m.cursor.Current().Number != 3 {
		t.Errorf("expected the window held on line 3 of Step 1, got line %d of Step %d", m.cursor.Current().Number, m.view.Position)
	}
}

func TestAWindowCatchesUpOnceItsNoteIsCanceled(t *testing.T) {
	m, _, _ := draftingModel(t)
	m = press(m, "c")
	onLine12, _ := movedElsewhere()
	m = catchUp(m, onLine12)

	m = catchUp(key(m, tea.KeyMsg{Type: tea.KeyEsc}), onLine12)

	if got := m.cursor.Current().Number; got != 12 {
		t.Errorf("expected the window to follow the cursor to line 12 once the note was canceled, got line %d", got)
	}
}

func TestANoteHeldStillIsRaisedOnTheStepItBeganOn(t *testing.T) {
	m, rec, _ := draftingModel(t)
	m = press(press(m, "c"), "NOTE-draft")
	_, onStep2 := movedElsewhere()
	m = catchUp(m, onStep2)

	key(m, tea.KeyMsg{Type: tea.KeyEnter})

	if len(rec.raised) != 1 || rec.raised[0]["step"] != float64(1) {
		t.Errorf("expected the Comment raised on Step 1, got %+v", rec.raised)
	}
}

// dbn lets go of a draft no longer reported, as a window killed with a note
// open leaves it, so the window reports it again with each poll.
func TestAWindowReportsItsOpenDraftAgainWithEachPoll(t *testing.T) {
	m, _, reports := draftingModel(t)
	m = press(m, "c")

	m.Update(tickMsg{})

	want := daemon.DraftReportWire{Window: "WINDOW-this", Open: true}
	if len(*reports) != 2 || (*reports)[0] != want || (*reports)[1] != want {
		t.Errorf("expected the open draft reported again on the poll, got %+v", *reports)
	}
}

func TestAWindowReportsTheDraftItOpensAndCloses(t *testing.T) {
	m, _, reports := draftingModel(t)

	m = press(m, "c")
	key(m, tea.KeyMsg{Type: tea.KeyEsc})

	want := []daemon.DraftReportWire{{Window: "WINDOW-this", Open: true}, {Window: "WINDOW-this"}}
	if len(*reports) != 2 || (*reports)[0] != want[0] || (*reports)[1] != want[1] {
		t.Errorf("expected the draft reported opened and then closed, got %+v", *reports)
	}
}
