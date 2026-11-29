package tui

import (
	"fmt"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/probertson/diff-by-numbers/internal/cursor"
	"github.com/probertson/diff-by-numbers/internal/present"
)

// keyPress is a key pressed on a screen: its name, and the message it came in,
// which a key no action takes is handed on as.
type keyPress struct {
	screen present.Screen
	key    string
	msg    tea.Msg
}

// handler is how the TUI takes an action.
type handler func(m model, press keyPress) (tea.Model, tea.Cmd)

// handlers is how the TUI takes each action in present's list. A key inside a
// Review names its action from the list and is taken here, so what the keybar
// offers and what the keys do come from the one list, an armed y/n's answer
// included. Only the text typed into a note is read as keys rather than
// actions.
var handlers = map[present.ActionID]handler{
	present.Continue: advance,
	present.Advance:  advance,
	present.Back: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.client.intent("/back")
		return m, m.refresh()
	},
	present.Overview: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.client.intent("/goto/0")
		m.mode = modeReview // leaving the conclusion screen, when it is on
		return m, m.refresh()
	},
	present.Chapter: func(m model, press keyPress) (tea.Model, tea.Cmd) {
		// A digit with no Chapter behind it — past the last, or in a Round
		// without Chapters — does nothing.
		if _, ok := m.chapter(int(press.key[0] - '0')); !ok {
			return m, nil
		}
		m.client.intent("/chapter/" + press.key)
		return m, m.refresh()
	},
	present.List: func(m model, press keyPress) (tea.Model, tea.Cmd) {
		// From the conclusion screen the full list, whatever the Reviewer was
		// last filtered to on a Step: from there they are looking over
		// everything they raised, not one line of it.
		if press.screen == present.ScreenConclusion {
			m.openList(modeConclusion)
		} else {
			m.openList(modeReview)
		}
		return m, nil
	},
	present.Compare: func(m model, press keyPress) (tea.Model, tea.Cmd) {
		// What the round is compared with is the whole review's choice, not
		// one Step's, so it is the daemon's to hold (#57): the rows come back
		// already shaded.
		if m.view != nil && m.view.PreviousRound > 0 {
			m.client.intent("/since-previous")
			return m, m.refresh()
		}
		return m.scroll(press)
	},
	present.ReRaise:   reRaise,
	present.HandOff:   func(m model, _ keyPress) (tea.Model, tea.Cmd) { return m.handOff() },
	present.Answer:    func(m model, _ keyPress) (tea.Model, tea.Cmd) { return m.answer() },
	present.Resume:    resume,
	present.Exit:      exit,
	present.Interrupt: func(m model, _ keyPress) (tea.Model, tea.Cmd) { return m, tea.Quit },
	present.Inbox: func(m model, press keyPress) (tea.Model, tea.Cmd) {
		// Setting a review aside is not handing it off: it keeps its place,
		// its Comments and its Steps seen, and the Reviewer comes back to
		// exactly this.
		if m.openReview == "" {
			return m.scroll(press)
		}
		return m.toInbox(), nil
	},
	present.OpenPage: func(m model, press keyPress) (tea.Model, tea.Cmd) {
		if _, ok := m.pageURL(); !ok {
			return m.scroll(press)
		}
		return m.openPage(), nil
	},
	present.LeaveConclusion: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.mode = modeReview // the daemon never left the last Step
		return m, nil
	},
	present.ReviewRevision: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		if m.doneState() != doneRevision {
			return m, nil
		}
		m.mode = modeReview
		m.status = ""
		return m, m.refresh()
	},

	present.Up:   func(m model, press keyPress) (tea.Model, tea.Cmd) { return m.move(press, -1) },
	present.Down: func(m model, press keyPress) (tea.Model, tea.Cmd) { return m.move(press, 1) },
	present.ExtendUp: onCode(func(m model) (tea.Model, tea.Cmd) {
		m.noteBoundary(m.cursor.extend(-1))
		return m, nil
	}),
	present.ExtendDown: onCode(func(m model) (tea.Model, tea.Cmd) {
		m.noteBoundary(m.cursor.extend(1))
		return m, nil
	}),
	present.Select: onCode(func(m model) (tea.Model, tea.Cmd) {
		m.cursor.ToggleSelect()
		return m, nil
	}),
	present.StopSelecting: stepOnly(func(m model) (tea.Model, tea.Cmd) {
		m.cursor.ClearSelection()
		return m, nil
	}),
	present.Wrap: stepOnly(func(m model) (tea.Model, tea.Cmd) {
		// Wrapping is only how the code is drawn, so the toggle holds for the
		// whole review rather than this Step, and the cursor does not move.
		m.wrapAll = !m.wrapAll
		return m, nil
	}),
	present.Source: stepOnly(func(m model) (tea.Model, tea.Cmd) {
		m.toggleSource()
		return m, nil
	}),
	present.Expand: stepOnly(func(m model) (tea.Model, tea.Cmd) {
		if len(m.cursor.Rows()) == 0 {
			m.status = "nothing to expand on this Step"
			return m, nil
		}
		m.cursor.ClearSelection()
		m.toggleAcknowledgement()
		return m, nil
	}),
	present.Copy:    onCode(func(m model) (tea.Model, tea.Cmd) { return m, m.copyAnchor() }),
	present.Edit:    onCode(editAtCursor),
	present.Comment: onCode(commentOnSelection),

	present.EditListed: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		list := m.filteredComments()
		if m.commentCursor < len(list) {
			comment := list[m.commentCursor]
			m.editingID = comment.ID
			m.pendingCode = comment.Anchor
			return m, m.openEditor(m.commentEditor(), comment.Note, modeList)
		}
		return m, nil
	},
	present.WithdrawListed: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		if m.commentCursor < len(m.filteredComments()) {
			m.confirmingDelete = true
		}
		return m, nil
	},
	present.CloseList: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.commentFilter = commentFilter{}
		m.mode = m.listReturn
		return m, nil
	},

	present.Save: saveNote,
	present.Delete: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		// Delete only makes sense against an existing Comment; while
		// composing a new one there is nothing yet to delete.
		if m.editingID > 0 {
			m.confirmingDelete = true
		}
		return m, nil
	},
	present.Cancel: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.editingID = 0
		m.reraisingID = 0
		m.writing = noteEditor{}
		m.mode = m.noteReturn
		m.note.Blur()
		return m, nil
	},
	present.NewLine: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.note.InsertString("\n")
		return m, nil
	},

	present.ReRaiseChosen: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		offered := m.reRaisableDispositions()
		if m.reraiseCursor >= len(offered) {
			return m, nil
		}
		// The note editor opens over the original wording rather than sending
		// it straight back: the Reviewer read the agent's reasoning, and a
		// push-back that answers it lands better than the same sentence
		// repeated (#80).
		disposition := offered[m.reraiseCursor]
		m.reraisingID = disposition.CommentID
		m.editingID = 0
		m.pendingCode = disposition.Anchor
		// Back to wherever R was pressed, not to a Step: the Reviewer who
		// pushed back from the conclusion screen was on their way out, not in.
		return m, m.openEditor(reraiseEditor(), disposition.Note, m.reraiseReturn)
	},
	present.CloseReRaise: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.mode = m.reraiseReturn
		return m, nil
	},

	present.GoToQuestion: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		unanswered := m.unansweredQuestions()
		if m.questionCursor >= m.outstandingCount() {
			return m, nil
		}
		// A draft is finished in the window it is open in.
		if m.questionCursor >= len(unanswered) {
			m.mode = m.handOffReturn
			m.status = "finish the draft in the window it is open in"
			return m, nil
		}
		// The Overview, for a question asked on the Round.
		m.client.intent(fmt.Sprintf("/goto/%d", unanswered[m.questionCursor].Step))
		m.mode = modeReview
		return m, m.refresh()
	},
	present.HandOffAnyway: func(m model, _ keyPress) (tea.Model, tea.Cmd) { return m.finish() },
	present.CloseCheck: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.mode = m.handOffReturn
		return m, nil
	},

	present.AnswerChosen: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		here := m.questionsHere()
		if m.questionCursor >= len(here) {
			return m, nil
		}
		// Back to the list after, so the Reviewer goes on to the next question
		// rather than having to press a again to find it.
		chosen := here[m.questionCursor]
		return m, m.openEditor(answerEditor(chosen), chosen.Answer, modeQuestions)
	},
	present.WithdrawCarried: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		here := m.questionsHere()
		if m.questionCursor < len(here) && here[m.questionCursor].CarriedOver {
			m.confirmingDelete = true
			return m, nil
		}
		m.status = "only a question carried over from a replaced Round can be withdrawn"
		return m, nil
	},
	present.CloseQuestions: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.mode = modeReview
		return m, nil
	},

	present.Confirm: func(m model, _ keyPress) (tea.Model, tea.Cmd) { return m.confirmed() },
	present.Decline: func(m model, _ keyPress) (tea.Model, tea.Cmd) {
		m.confirmingDelete = false // back to what was asked over, a note intact
		return m, nil
	},
}

// act takes the action a key names on its screen, handing a key no action
// takes on to scroll.
func (m model) act(press keyPress) (tea.Model, tea.Cmd) {
	action, ok := present.ActionFor(press.screen, press.key)
	if !ok {
		return m.scroll(press)
	}
	return handlers[action.ID](m, press)
}

// scroll hands a key on to the viewport, which only the Overview, a Chapter's
// intro and the wait for a Round scroll through; a Step is cursor-driven, and
// every other screen takes its keys as actions or not at all.
func (m model) scroll(press keyPress) (tea.Model, tea.Cmd) {
	switch press.screen {
	case present.ScreenWaiting, present.ScreenOverview, present.ScreenIntro:
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(press.msg)
		return m, cmd
	}
	return m, nil
}

// stepOnly is an action taken on a Step, and nowhere else.
func stepOnly(take func(m model) (tea.Model, tea.Cmd)) handler {
	return func(m model, press keyPress) (tea.Model, tea.Cmd) {
		if !m.inStep() {
			return m.scroll(press)
		}
		return take(m)
	}
}

// onCode is an action taken on a line of code or a block of a Document: only
// they can be selected, commented on or anchored — not an Acknowledgement's
// stop, and nothing on a Step with no readable code.
func onCode(take func(m model) (tea.Model, tea.Cmd)) handler {
	return stepOnly(func(m model) (tea.Model, tea.Cmd) {
		if !m.cursor.OnCode() {
			m.status = m.noInteractionHint()
			return m, nil
		}
		return take(m)
	})
}

// advance goes on to the next stop. Advancing past the last Step lands on the
// conclusion screen — the pre-finish bookend to the Overview — rather than
// silently no-opping. It is TUI-only: the daemon stays at the last Step.
func advance(m model, _ keyPress) (tea.Model, tea.Cmd) {
	if m.inStep() && m.view.Position == m.view.StepCount {
		m.mode = modeConclusion
		return m, nil
	}
	m.client.intent("/advance")
	return m, m.refresh()
}

// move is the arrows: through whatever list is on screen, or the cursor
// through a Step, or the viewport anywhere else.
func (m model) move(press keyPress, by int) (tea.Model, tea.Cmd) {
	// nudge moves a list's cursor one item, short of either end of a list of
	// length items.
	nudge := func(at, length int) int {
		switch {
		case by < 0 && at > 0:
			return at - 1
		case by > 0 && at < length-1:
			return at + 1
		}
		return at
	}
	switch press.screen {
	case present.ScreenList:
		m.commentCursor = nudge(m.commentCursor, len(m.filteredComments()))
	case present.ScreenReRaise:
		m.reraiseCursor = nudge(m.reraiseCursor, len(m.reRaisableDispositions()))
	case present.ScreenHandOffCheck:
		m.questionCursor = nudge(m.questionCursor, m.outstandingCount())
	case present.ScreenQuestions:
		m.questionCursor = nudge(m.questionCursor, len(m.questionsHere()))
	default:
		if !m.inStep() {
			return m.scroll(press)
		}
		if m.pageBlock(by) {
			return m, nil
		}
		was := m.cursor.At()
		m.noteBoundary(m.cursor.move(by))
		// Coming up into a block taller than the pane lands on its end, which
		// is the part of it nearest where the Reviewer was reading.
		if height, page, tall := m.tallBlock(); by < 0 && tall && m.cursor.At() != was {
			m.cursor.scroll = height - page
		}
	}
	return m, nil
}

// reRaise opens the choice of a decline or an answer to push back on. From
// the conclusion screen, which carries the count of what is still standing, it
// is the last chance to push back before the hand-off (#80).
func reRaise(m model, press keyPress) (tea.Model, tea.Cmd) {
	back := modeReview
	if press.screen == present.ScreenConclusion {
		back = modeConclusion
	}
	if len(m.reRaisableDispositions()) == 0 {
		// Two different nothings: the agent turned nothing down, or the
		// Reviewer has already pushed back on everything it did.
		if len(m.disputable()) == 0 && back == modeReview {
			m.status = "no declined or answered Comments to re-raise"
		} else {
			m.status = "every declined or answered Comment is already re-raised"
		}
		return m, nil
	}
	m.reraiseCursor = 0
	m.reraiseReturn = back
	m.mode = modeReraise
	return m, nil
}

// resume reopens a handed-off review for more editing. On the handed-off
// screen's revision face it goes into the new round instead, for muscle
// memory.
func resume(m model, press keyPress) (tea.Model, tea.Cmd) {
	if press.screen == present.ScreenDone && m.doneState() == doneRevision {
		m.mode = modeReview
		m.status = ""
		return m, m.refresh()
	}
	if press.screen != present.ScreenDone && (m.view == nil || !m.view.Finished) {
		return m.scroll(press)
	}
	m.client.reopen()
	m.mode = modeReview
	m.status = "review resumed — add or change anything, then h to hand off again"
	return m, m.refresh()
}

// exit leaves the TUI. On the handed-off screen the round is finished, so
// there is nothing to guard in any state.
func exit(m model, press keyPress) (tea.Model, tea.Cmd) {
	if press.screen == present.ScreenDone {
		return m, tea.Quit
	}
	return m.quit()
}

// editAtCursor edits the Comment on the cursor's line, or lists them to choose
// from when there are several.
func editAtCursor(m model) (tea.Model, tea.Cmd) {
	if m.view.Finished {
		m.status = "review is handed off — press r to resume before editing"
		return m, nil
	}
	here := m.commentsAtCursor()
	switch len(here) {
	case 0:
		m.status = "no Comment on this line to edit"
	case 1:
		m.editingID = here[0].ID
		m.pendingCode = here[0].Anchor
		return m, m.openEditor(m.commentEditor(), here[0].Note, modeReview)
	default:
		m.openList(modeReview)
		m.commentFilter = m.cursorFilter()
	}
	return m, nil
}

// commentOnSelection opens a fresh Comment on the selection, or on the
// cursor's line with nothing selected.
func commentOnSelection(m model) (tea.Model, tea.Cmd) {
	if m.view.Finished {
		m.status = "review is handed off — press r to resume before commenting"
		return m, nil
	}
	run, ok := m.cursor.Selection()
	if !ok {
		m.status = oneExcerptStatus
		return m, nil
	}
	m.editingID = 0 // c always adds a fresh comment, never edits
	m.pendingSel = run
	if code, ok := m.client.composeAnchor(run); ok {
		m.pendingCode = code
	} else {
		m.pendingCode = ""
	}
	return m, m.openEditor(m.commentEditor(), "", modeReview)
}

// saveNote sends what the note editor holds and closes it.
func saveNote(m model, _ keyPress) (tea.Model, tea.Cmd) {
	status := m.editor().submit(m, m.note.Value())
	if m.noteReturn == modeList {
		// The List has no status row, so the message would go unseen and then
		// surface on the next Step. Clearing rather than skipping the
		// assignment also takes down anything left over from before.
		status = ""
	}
	m.status = status
	m.editingID = 0
	m.reraisingID = 0
	m.writing = noteEditor{}
	m.cursor.ClearSelection()
	m.mode = m.noteReturn
	m.note.Blur()
	return m, m.refresh()
}

// actionScreen is which of present's screens this window shows.
func (m model) actionScreen() present.Screen {
	switch m.mode {
	case modeNote:
		return present.ScreenNote
	case modeList:
		return present.ScreenList
	case modeReraise:
		return present.ScreenReRaise
	case modeUnanswered:
		return present.ScreenHandOffCheck
	case modeQuestions:
		return present.ScreenQuestions
	case modeConclusion:
		return present.ScreenConclusion
	case modeDone:
		return present.ScreenDone
	}
	switch {
	case m.view == nil || !m.view.Posted:
		return present.ScreenWaiting
	case m.onIntro():
		return present.ScreenIntro
	case m.onOverview():
		return present.ScreenOverview
	}
	return present.ScreenStep
}

// actionContext is what decides the actions this window offers on the screen
// it shows, and how it labels them.
func (m model) actionContext() present.Context {
	_, page := m.pageURL()
	c := present.Context{
		Screen:         m.actionScreen(),
		Page:           page,
		Questions:      len(m.questionsHere()) > 0,
		ReRaisable:     len(m.reRaisableDispositions()) > 0,
		WrapAll:        m.wrapAll,
		ShowSource:     m.showSource,
		Saves:          m.editingID > 0 || m.editor().saves,
		EditingComment: m.editingID > 0,
		CarriedOver:    len(carriedQuestions(m.questionsHere())) > 0,
		Revision:       m.doneState() == doneRevision,
	}
	if m.view != nil {
		c.Steps, c.Chapters = m.view.StepCount, len(m.view.Chapters)
		c.PreviousRound, c.SincePreviousRound = m.view.PreviousRound, m.view.SincePreviousRound
	}
	if m.inStep() && len(m.cursor.Rows()) > 0 {
		line := m.cursor.Current()
		_, commented := m.commentAtCursor()
		c.Lines = true
		c.Selecting = m.cursor.Selecting()
		c.OnCode = line.Kind == cursor.Code
		c.CommentHere = commented
		c.OnAcknowledgement = line.Ack >= 0
		c.Expanded = line.Ack >= 0 && m.cursor.IsExpanded(line.Ack)
		c.Document = m.showsDocument()
	}
	return c
}

// keysOn is the two keybar rows on a screen: its own, above, and the
// persistent row under it.
func (m model) keysOn(screen present.Screen) (own, persistent string) {
	c := m.actionContext()
	c.Screen = screen
	ownRow, persistentRow := present.Keybar(c)
	return m.keybarOf(ownRow), m.keybarOf(persistentRow)
}

// keys is the two keybar rows on the screen this window shows.
func (m model) keys() (own, persistent string) { return m.keysOn(m.actionScreen()) }

// keybarOf draws a row of hints, opening the page a link to it.
func (m model) keybarOf(row []present.Hint) string {
	tokens := make([]string, 0, len(row))
	for _, hint := range row {
		text := hint.Text()
		if url, ok := m.pageURL(); ok && slices.Contains(hint.Actions, present.OpenPage) {
			text = hyperlink(url, text)
		}
		tokens = append(tokens, text)
	}
	return keybar(tokens...)
}
