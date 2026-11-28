package tui

import (
	"strings"
	"testing"

	"github.com/probertson/diff-by-numbers/internal/daemon"
	"github.com/probertson/diff-by-numbers/internal/present"
)

// footer is the two rows View draws at the bottom of the screen: the stateful
// row above, empty when there is none, and the persistent row under it. The
// window is made wide and tall enough that neither row wraps and a gap always
// stands above them.
func footer(m model) (stateful, persistent string) {
	m.width, m.height, m.ready = 400, 80, true
	m.note = newNote(m.width)
	lines := strings.Split(m.View(), "\n")
	trim := func(line string) string { return strings.TrimRight(line, " ") }
	return trim(lines[len(lines)-2]), trim(lines[len(lines)-1])
}

// stepGlobals is the persistent row on a Step of a three-Step Round with no
// Chapters and no page to open.
var stepGlobals = keybar("←/→ go to Step", "g Overview", "l list", "h hand off", "i inbox", "q exit")

// keybarOn is a model on a Step of a three-Step Round, as the keybar tests
// start from.
func keybarOn(t *testing.T, step *daemon.StepWire) model {
	t.Helper()
	m := stepModel(t, step)
	m.view.StepCount, m.view.Position = 3, 2
	m.client.review = ""
	m.syncCursor()
	return m
}

func TestTheKeybarsReadTheSameOnEveryScreen(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		model                func(t *testing.T) model
		stateful, persistent string
	}{
		{
			name:       "waiting for a Round",
			model:      func(*testing.T) model { return model{mode: modeReview, view: &daemon.ViewWire{}} },
			persistent: keybar("q exit"),
		},
		{
			name: "the Overview",
			model: func(*testing.T) model {
				return model{mode: modeReview, view: &daemon.ViewWire{Posted: true, StepCount: 3}}
			},
			stateful:   keybar("enter begin", "↑/↓ scroll"),
			persistent: stepGlobals,
		},
		{
			name: "the Overview of a Revision Round with questions and declines",
			model: func(*testing.T) model {
				return model{mode: modeReview, view: &daemon.ViewWire{
					Posted: true, StepCount: 3, PreviousRound: 2,
					RoundQuestions: []daemon.QuestionWire{{ID: 1, Text: "why?"}},
					Dispositions:   []daemon.DispositionWire{{CommentID: 4, Status: "declined", Note: "n"}},
				}}
			},
			stateful:   keybar("enter begin", "↑/↓ scroll", "a answer", "R re-raise a decline or answer", "b show only changes since round 2"),
			persistent: stepGlobals,
		},
		{
			name: "the Overview of a one-Step Round with Chapters and a page",
			model: func(*testing.T) model {
				return model{mode: modeReview, client: client{base: "http://dbn.test", review: "a1"}, view: &daemon.ViewWire{
					Posted: true, StepCount: 1,
					Chapters: []daemon.ChapterWire{{Name: "one"}, {Name: "two"}, {Name: "three"}},
				}}
			},
			stateful: keybar("enter begin", "↑/↓ scroll"),
			persistent: keybar("→ go to Step", "1-3 go to Chapter", "g Overview", "l list", "h hand off", "i inbox",
				hyperlink("http://dbn.test"+daemon.PagePath("a1"), "p open in browser"), "q exit"),
		},
		{
			name: "a Chapter's intro",
			model: func(*testing.T) model {
				return model{mode: modeReview, view: &daemon.ViewWire{
					Posted: true, StepCount: 3, ChapterIntro: 1,
					Chapters: []daemon.ChapterWire{{Name: "one"}},
				}}
			},
			stateful:   keybar("enter continue", "↑/↓ scroll"),
			persistent: keybar("←/→ go to Step", "1 go to Chapter", "g Overview", "l list", "h hand off", "i inbox", "q exit"),
		},
		{
			name:       "a line of code",
			model:      func(t *testing.T) model { return keybarOn(t, tallStep()) },
			stateful:   keybar("↑/↓ move", "<space>/v select", "y copy", "c comment", "w wrap all lines"),
			persistent: stepGlobals,
		},
		{
			name: "a commented line of a Revision Round with a question, every line wrapped",
			model: func(t *testing.T) model {
				step := tallStep()
				step.Questions = []daemon.QuestionWire{{ID: 1, Step: 2, Text: "why?"}}
				m := keybarOn(t, step)
				m.view.PreviousRound, m.view.SincePreviousRound = 1, true
				m.view.Comments = []daemon.CommentWire{{ID: 1, Step: 2, File: "revision.go",
					Segments: []daemon.SegmentWire{{Side: "new", FirstLine: 1, LastLine: 1}}}}
				m.wrapAll = true
				return m
			},
			stateful: keybar("↑/↓ move", "a answer", "<space>/v select", "y copy", "c comment", "e edit",
				"w wrap cursor line only", "b show all changes under review"),
			persistent: stepGlobals,
		},
		{
			name: "selecting code",
			model: func(t *testing.T) model {
				return press(keybarOn(t, tallStep()), "v")
			},
			stateful:   keybar("↑/↓ extend", "y copy", "c comment", "w wrap all lines", "<esc> stop selecting"),
			persistent: stepGlobals,
		},
		{
			name: "selecting in a Document",
			model: func(t *testing.T) model {
				return press(keybarOn(t, documentStep(retries())), "v")
			},
			stateful:   keybar("↑/↓ extend", "y copy", "c comment", "w wrap all lines", "s show source", "<esc> stop selecting"),
			persistent: stepGlobals,
		},
		{
			name: "a Document shown as source",
			model: func(t *testing.T) model {
				return press(keybarOn(t, documentStep(retries())), "s")
			},
			stateful:   keybar("↑/↓ move", "<space>/v select", "y copy", "c comment", "w wrap all lines", "s show formatted"),
			persistent: stepGlobals,
		},
		{
			name: "a collapsed Acknowledgement",
			model: func(t *testing.T) model {
				return press(keybarOn(t, ackStep()), "down")
			},
			stateful:   keybar("↑/↓ move", "x expand", "w wrap all lines"),
			persistent: stepGlobals,
		},
		{
			name: "the code of an expanded Acknowledgement",
			model: func(t *testing.T) model {
				return press(press(keybarOn(t, ackStep()), "down"), "x")
			},
			stateful:   keybar("↑/↓ move", "<space>/v select", "y copy", "c comment", "x collapse", "w wrap all lines"),
			persistent: stepGlobals,
		},
		{
			name: "a Step with nothing to stop on",
			model: func(t *testing.T) model {
				return keybarOn(t, &daemon.StepWire{Name: "Explain", Explanation: "x"})
			},
			persistent: stepGlobals,
		},
		{
			name:       "the conclusion screen",
			model:      func(*testing.T) model { return concludingModel() },
			persistent: keybar("← back", "g Overview", "l list", "h hand off", "i inbox", "q exit"),
		},
		{
			name: "the Comment List",
			model: func(t *testing.T) model {
				m := keybarOn(t, tallStep())
				m.mode = modeList
				return m
			},
			persistent: keybar("↑/↓ move", "e edit", "d withdraw", "<esc> back"),
		},
		{
			name: "a new Comment",
			model: func(t *testing.T) model {
				m := keybarOn(t, tallStep())
				m.mode = modeNote
				return m
			},
			persistent: keybar("enter add", "<esc> cancel"),
		},
		{
			name: "editing a Comment",
			model: func(t *testing.T) model {
				m := keybarOn(t, tallStep())
				m.mode, m.editingID = modeNote, 1
				return m
			},
			persistent: keybar("enter save", "ctrl+d delete", "<esc> cancel"),
		},
		{
			name: "an Answer",
			model: func(t *testing.T) model {
				m := keybarOn(t, tallStep())
				m.mode, m.writing = modeNote, answerEditor(daemon.QuestionWire{ID: 1, Text: "why?"})
				return m
			},
			persistent: keybar("enter save", "<esc> cancel"),
		},
		{
			name: "choosing a decline to re-raise",
			model: func(*testing.T) model {
				return model{mode: modeReraise, view: &daemon.ViewWire{Posted: true, StepCount: 3}}
			},
			persistent: keybar("↑/↓ move", "enter re-raise", "<esc> back"),
		},
		{
			name: "the Hand Off check",
			model: func(*testing.T) model {
				return model{mode: modeUnanswered, view: &daemon.ViewWire{Posted: true, StepCount: 3,
					Questions: []daemon.QuestionWire{{ID: 1, Step: 1, Text: "why?"}}}}
			},
			persistent: keybar("↑/↓ move", "enter go to it", "h hand off anyway", "<esc> back"),
		},
		{
			name: "choosing an Agent Question",
			model: func(*testing.T) model {
				return model{mode: modeQuestions, view: &daemon.ViewWire{Posted: true, StepCount: 3,
					RoundQuestions: []daemon.QuestionWire{{ID: 1, Text: "why?"}, {ID: 2, Text: "how?"}}}}
			},
			persistent: keybar("↑/↓ move", "enter answer", "<esc> back"),
		},
		{
			name: "choosing an Agent Question with one carried over",
			model: func(*testing.T) model {
				return model{mode: modeQuestions, view: &daemon.ViewWire{Posted: true, StepCount: 3,
					Questions: []daemon.QuestionWire{{ID: 1, Text: "why?", Answer: "because", CarriedOver: true}}}}
			},
			persistent: keybar("↑/↓ move", "enter answer", "d withdraw carried over", "<esc> back"),
		},
		{
			name:       "handed off",
			model:      func(*testing.T) model { return handedOffModel([]string{"seen"}) },
			persistent: keybar("r resume", "i inbox", "q exit"),
		},
		{
			name: "a Revision Round arrived",
			model: func(*testing.T) model {
				m := handedOffModel([]string{"seen"})
				m.view.Finished = false
				return m
			},
			persistent: keybar("enter review revision", "i inbox", "q exit"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.model(t)

			stateful, persistent := footer(m)

			if stateful != tc.stateful {
				t.Errorf("stateful row:\n got %q\nwant %q", stateful, tc.stateful)
			}
			if persistent != tc.persistent {
				t.Errorf("persistent row:\n got %q\nwant %q", persistent, tc.persistent)
			}
		})
	}
}

// Every action in the shared list is one the TUI can take, so an action added
// to the list fails here until the TUI handles its key.
func TestEveryActionInTheListHasATUIHandler(t *testing.T) {
	for _, action := range present.Actions {
		if _, ok := handlers[action.ID]; !ok {
			t.Errorf("the TUI has no handler for %q", action.ID)
		}
	}
}
