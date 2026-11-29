package present

import (
	"fmt"
	"slices"
)

// ActionID names something the Reviewer can do inside a Review. Each surface
// takes an action by its ID, so the keybar a surface draws and what its keys
// do come from the one list of Actions.
type ActionID string

// The actions inside a Review, in the order Actions holds them.
const (
	Continue        ActionID = "continue"
	Up              ActionID = "up"
	Down            ActionID = "down"
	ExtendUp        ActionID = "extend-up"
	ExtendDown      ActionID = "extend-down"
	Answer          ActionID = "answer"
	Select          ActionID = "select"
	Copy            ActionID = "copy"
	Comment         ActionID = "comment"
	Edit            ActionID = "edit"
	Expand          ActionID = "expand"
	ReRaise         ActionID = "re-raise"
	Wrap            ActionID = "wrap"
	Source          ActionID = "source"
	Compare         ActionID = "compare"
	StopSelecting   ActionID = "stop-selecting"
	EditListed      ActionID = "edit-listed"
	WithdrawListed  ActionID = "withdraw-listed"
	CloseList       ActionID = "close-list"
	Save            ActionID = "save"
	Delete          ActionID = "delete"
	Cancel          ActionID = "cancel"
	NewLine         ActionID = "new-line"
	ReRaiseChosen   ActionID = "re-raise-chosen"
	CloseReRaise    ActionID = "close-re-raise"
	GoToQuestion    ActionID = "go-to-question"
	HandOffAnyway   ActionID = "hand-off-anyway"
	CloseCheck      ActionID = "close-check"
	AnswerChosen    ActionID = "answer-chosen"
	WithdrawCarried ActionID = "withdraw-carried"
	CloseQuestions  ActionID = "close-questions"
	Confirm         ActionID = "confirm"
	Decline         ActionID = "decline"
	ReviewRevision  ActionID = "review-revision"
	Resume          ActionID = "resume"
	Back            ActionID = "back"
	LeaveConclusion ActionID = "leave-conclusion"
	Advance         ActionID = "advance"
	Chapter         ActionID = "chapter"
	Overview        ActionID = "overview"
	List            ActionID = "list"
	HandOff         ActionID = "hand-off"
	Inbox           ActionID = "inbox"
	OpenPage        ActionID = "open-page"
	Exit            ActionID = "exit"
	Interrupt       ActionID = "interrupt"
)

// Screen is what a window shows of an open Review, which decides the actions
// on offer there.
type Screen int

const (
	// ScreenWaiting is a Review with no Round posted yet.
	ScreenWaiting Screen = iota
	ScreenOverview
	// ScreenIntro is a Chapter's intro.
	ScreenIntro
	ScreenStep
	// ScreenConclusion is the screen past the last Step, before a Hand Off.
	ScreenConclusion
	// ScreenList is the Comment List.
	ScreenList
	// ScreenNote is a Comment or an Answer being written.
	ScreenNote
	// ScreenReRaise is choosing a declined or answered Comment to re-raise.
	ScreenReRaise
	// ScreenHandOffCheck lists what is outstanding before a Hand Off.
	ScreenHandOffCheck
	// ScreenQuestions is choosing which of several Agent Questions to answer.
	ScreenQuestions
	// ScreenDone is the handed-off screen.
	ScreenDone
	// ScreenConfirm is a y/n asked before something is deleted or withdrawn,
	// over the screen it was asked on.
	ScreenConfirm
)

// The y/n a surface asks before deleting or withdrawing what it cannot get
// back.
const (
	DeleteCommentPrompt    = "Delete this Comment? (y/n)"
	WithdrawQuestionPrompt = "Withdraw this carried-over question and its Answer? (y/n)"
)

// The screens of a Review that move through its Round, where the review's own
// keys are live.
var reviewing = []Screen{ScreenWaiting, ScreenOverview, ScreenIntro, ScreenStep}

// The screens a Step's, the Overview's and an intro's two keybar rows are
// drawn on.
var twoRows = []Screen{ScreenOverview, ScreenIntro, ScreenStep}

// Context is what a surface knows of where the Reviewer is, which decides the
// actions it offers and how it labels them.
type Context struct {
	Screen Screen
	// Steps and Chapters count the Round's Steps and Chapters.
	Steps, Chapters int
	// PreviousRound is the round a Revision Round can be compared with, or 0,
	// and SincePreviousRound whether it is.
	PreviousRound      int
	SincePreviousRound bool
	// Questions is whether there are Agent Questions here to answer, and
	// ReRaisable whether a decline or an answer is left to push back on.
	Questions, ReRaisable bool
	// Page is whether there is a page to open.
	Page bool

	// On a Step: Lines is whether the Step has anywhere for the cursor to
	// stop, Selecting whether a selection is being made, OnCode whether the
	// cursor is on a line of code or a block of a Document, CommentHere
	// whether a Comment is raised there, OnAcknowledgement whether the cursor
	// is on an Acknowledgement or its code and Expanded whether that is
	// expanded, Document whether the Step shows a Document, and WrapAll and
	// ShowSource the reading aids as they stand.
	Lines, Selecting, OnCode, CommentHere bool
	OnAcknowledgement, Expanded           bool
	Document, WrapAll, ShowSource         bool

	// Writing a note: Saves is whether enter saves an edit or an Answer
	// rather than adding a Comment, and EditingComment whether the note is a
	// Comment already raised, which can be deleted.
	Saves, EditingComment bool
	// CarriedOver is whether a question carried over from a replaced Round is
	// among those to choose from.
	CarriedOver bool
	// Revision is whether a Revision Round has arrived on the handed-off
	// screen.
	Revision bool
}

// Action is something the Reviewer can do inside a Review.
type Action struct {
	ID ActionID
	// Keys are the keys that take the action, as Bubble Tea names them.
	Keys []string
	// Screens are where the keys are live.
	Screens []Screen
	// Global puts the action in the gray row under a Step, the Overview or an
	// intro, with the actions every one of them offers, rather than in the
	// row of the screen's own.
	Global bool
	// Key and Label are how the keybar names the action, unless it varies.
	Key, Label string
	// TUIOnly marks an action only the TUI takes: setting the Review aside,
	// opening the page and leaving dbn. The page neither offers it nor takes
	// its key, which it leaves to the browser.
	TUIOnly bool
	// shown are the screens the keybar offers the action on, which when
	// narrows further. An action shown nowhere is a key the keybar leaves
	// out.
	shown []Screen
	when  func(Context) bool
	// varies names the action where its key or label depends on the
	// context.
	varies func(Context) (key, label string)
}

// Hint is one entry of a keybar: a key and what it does, for one action or
// for neighbors that share a label, such as "↑/↓ move".
type Hint struct {
	Actions    []ActionID
	Key, Label string
}

// Text is the hint as the keybar draws it, e.g. "g Overview".
func (h Hint) Text() string { return h.Key + " " + h.Label }

// hint is how the action is offered in this context, or false where it is
// not.
func (a Action) hint(c Context) (Hint, bool) {
	if !slices.Contains(a.shown, c.Screen) || (a.when != nil && !a.when(c)) {
		return Hint{}, false
	}
	key, label := a.Key, a.Label
	if a.varies != nil {
		key, label = a.varies(c)
	}
	return Hint{Actions: []ActionID{a.ID}, Key: key, Label: label}, true
}

// Keybar is the hints a screen offers, in order: those of the screen's own
// row, and the persistent row under it. A screen of one row has only the
// persistent row. Neighbors that share a label share a hint, their keys
// joined, so "↑" and "↓" read "↑/↓ move".
func Keybar(c Context) (own, persistent []Hint) {
	for _, action := range Actions {
		hint, ok := action.hint(c)
		if !ok {
			continue
		}
		if action.Global || !slices.Contains(twoRows, c.Screen) {
			persistent = joined(persistent, hint)
		} else {
			own = joined(own, hint)
		}
	}
	return own, persistent
}

// joined adds a hint to a row, into the hint before it when the two share a
// label.
func joined(row []Hint, hint Hint) []Hint {
	if n := len(row); n > 0 && row[n-1].Label == hint.Label {
		row[n-1].Key += "/" + hint.Key
		row[n-1].Actions = append(row[n-1].Actions, hint.Actions...)
		return row
	}
	return append(row, hint)
}

// ActionFor is the action a key takes on a screen, if any.
func ActionFor(screen Screen, key string) (Action, bool) {
	for _, action := range Actions {
		if slices.Contains(action.Screens, screen) && slices.Contains(action.Keys, key) {
			return action, true
		}
	}
	return Action{}, false
}

// on is a set of screens.
func on(screens ...Screen) []Screen { return screens }

// stepLine offers an action on a Step with somewhere for the cursor to stop,
// while no selection is being made.
func stepLine(c Context) bool { return c.Lines && !c.Selecting }

// onCode offers an action on a line of code or a block of a Document, or on
// a selection of them.
func onCode(c Context) bool { return c.Lines && (c.Selecting || c.OnCode) }

// moveLabel names the arrows: scrolling where there is no cursor, extending
// a selection being made, and moving otherwise.
func moveLabel(key string) func(Context) (string, string) {
	return func(c Context) (string, string) {
		switch {
		case c.Screen == ScreenOverview || c.Screen == ScreenIntro:
			return key, "scroll"
		case c.Screen == ScreenStep && c.Selecting:
			return key, "extend"
		}
		return key, "move"
	}
}

// arrows offers the arrows wherever there is something to move through.
func arrows(c Context) bool { return c.Screen != ScreenStep || c.Lines }

// digits are the keys that go to a Chapter.
var digits = []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}

// moving are the screens the arrows are offered on: those that move through
// the Round, and those that list things to choose from. They are live waiting
// for a Round too, which offers nothing but exit.
var (
	moving     = append(slices.Clone(twoRows), ScreenList, ScreenReRaise, ScreenHandOffCheck, ScreenQuestions)
	arrowsLive = append([]Screen{ScreenWaiting}, moving...)
)

// Everywhere in a Review a window can set the Review aside or open its page:
// every screen but a note being written, where the keys are text.
var everywhereButNote = []Screen{
	ScreenWaiting, ScreenOverview, ScreenIntro, ScreenStep, ScreenConclusion, ScreenList,
	ScreenReRaise, ScreenHandOffCheck, ScreenQuestions, ScreenDone,
}

// Actions is every action inside a Review, in the order the keybar offers
// them.
var Actions = []Action{
	{
		ID: Continue, Keys: []string{"enter"}, Screens: reviewing, shown: on(ScreenOverview, ScreenIntro),
		varies: func(c Context) (string, string) {
			if c.Screen == ScreenIntro {
				return "enter", "continue"
			}
			return "enter", "begin"
		},
	},
	{ID: Up, Keys: []string{"up", "k"}, Screens: arrowsLive, shown: moving, when: arrows, varies: moveLabel("↑")},
	{ID: Down, Keys: []string{"down", "j"}, Screens: arrowsLive, shown: moving, when: arrows, varies: moveLabel("↓")},
	{ID: ExtendUp, Keys: []string{"shift+up"}, Screens: on(ScreenStep)},
	{ID: ExtendDown, Keys: []string{"shift+down"}, Screens: on(ScreenStep)},
	{
		ID: Answer, Keys: []string{"a"}, Screens: reviewing, Key: "a", Label: "answer",
		shown: on(ScreenOverview, ScreenStep),
		when: func(c Context) bool {
			return c.Questions && (c.Screen == ScreenOverview || stepLine(c))
		},
	},
	{
		ID: Select, Keys: []string{"v", " "}, Screens: on(ScreenStep), Key: "<space>/v", Label: "select",
		shown: on(ScreenStep), when: func(c Context) bool { return stepLine(c) && c.OnCode },
	},
	{ID: Copy, Keys: []string{"y"}, Screens: on(ScreenStep), Key: "y", Label: "copy", shown: on(ScreenStep), when: onCode},
	{ID: Comment, Keys: []string{"c"}, Screens: on(ScreenStep), Key: "c", Label: "comment", shown: on(ScreenStep), when: onCode},
	{
		ID: Edit, Keys: []string{"e"}, Screens: on(ScreenStep), Key: "e", Label: "edit",
		shown: on(ScreenStep), when: func(c Context) bool { return stepLine(c) && c.OnCode && c.CommentHere },
	},
	{
		ID: Expand, Keys: []string{"x"}, Screens: on(ScreenStep),
		shown: on(ScreenStep), when: func(c Context) bool { return stepLine(c) && c.OnAcknowledgement },
		varies: func(c Context) (string, string) {
			if c.Expanded {
				return "x", "collapse"
			}
			return "x", "expand"
		},
	},
	{
		// Offered only while something is still open: once every decline and
		// answer has been pushed back on, R has nothing left to do (#80).
		ID: ReRaise, Keys: []string{"R"}, Screens: append(slices.Clone(reviewing), ScreenConclusion),
		Key: "R", Label: "re-raise a decline or answer",
		shown: on(ScreenOverview), when: func(c Context) bool { return c.ReRaisable },
	},
	{
		// Offered while selecting too, since comparing a long removal with its
		// replacement is exactly when a selection is being made.
		ID: Wrap, Keys: []string{"w"}, Screens: on(ScreenStep),
		shown: on(ScreenStep), when: func(c Context) bool { return c.Lines },
		varies: func(c Context) (string, string) {
			if c.WrapAll {
				return "w", "wrap cursor line only"
			}
			return "w", "wrap all lines"
		},
	},
	{
		ID: Source, Keys: []string{"s"}, Screens: on(ScreenStep),
		shown: on(ScreenStep), when: func(c Context) bool { return c.Lines && c.Document },
		varies: func(c Context) (string, string) {
			if c.ShowSource {
				return "s", "show formatted"
			}
			return "s", "show source"
		},
	},
	{
		ID: Compare, Keys: []string{"b"}, Screens: reviewing, shown: on(ScreenOverview, ScreenStep),
		when: func(c Context) bool {
			return c.PreviousRound > 0 && (c.Screen == ScreenOverview || stepLine(c))
		},
		varies: func(c Context) (string, string) {
			if c.SincePreviousRound {
				return "b", "show all changes under review"
			}
			return "b", fmt.Sprintf("show only changes since round %d", c.PreviousRound)
		},
	},
	{
		ID: StopSelecting, Keys: []string{"esc"}, Screens: on(ScreenStep), Key: "<esc>", Label: "stop selecting",
		shown: on(ScreenStep), when: func(c Context) bool { return c.Lines && c.Selecting },
	},

	{ID: EditListed, Keys: []string{"e", "enter"}, Screens: on(ScreenList), Key: "e", Label: "edit", shown: on(ScreenList)},
	{ID: WithdrawListed, Keys: []string{"d", "x"}, Screens: on(ScreenList), Key: "d", Label: "withdraw", shown: on(ScreenList)},
	{ID: CloseList, Keys: []string{"esc", "L", "q"}, Screens: on(ScreenList), Key: "<esc>", Label: "back", shown: on(ScreenList)},

	{
		ID: Save, Keys: []string{"enter"}, Screens: on(ScreenNote), shown: on(ScreenNote),
		varies: func(c Context) (string, string) {
			if c.Saves {
				return "enter", "save"
			}
			return "enter", "add"
		},
	},
	{
		// Delete only makes sense against an existing Comment; while composing
		// a new one there is nothing yet to delete.
		ID: Delete, Keys: []string{"ctrl+d"}, Screens: on(ScreenNote), Key: "ctrl+d", Label: "delete",
		shown: on(ScreenNote), when: func(c Context) bool { return c.EditingComment },
	},
	{ID: Cancel, Keys: []string{"esc"}, Screens: on(ScreenNote), Key: "<esc>", Label: "cancel", shown: on(ScreenNote)},
	{ID: NewLine, Keys: []string{"ctrl+j", "alt+enter", "shift+enter"}, Screens: on(ScreenNote)},

	{ID: ReRaiseChosen, Keys: []string{"enter"}, Screens: on(ScreenReRaise), Key: "enter", Label: "re-raise", shown: on(ScreenReRaise)},
	{ID: CloseReRaise, Keys: []string{"esc", "q", "R"}, Screens: on(ScreenReRaise), Key: "<esc>", Label: "back", shown: on(ScreenReRaise)},

	{ID: GoToQuestion, Keys: []string{"enter"}, Screens: on(ScreenHandOffCheck), Key: "enter", Label: "go to it", shown: on(ScreenHandOffCheck)},
	{ID: HandOffAnyway, Keys: []string{"h", "H"}, Screens: on(ScreenHandOffCheck), Key: "h", Label: "hand off anyway", shown: on(ScreenHandOffCheck)},
	{ID: CloseCheck, Keys: []string{"esc", "n"}, Screens: on(ScreenHandOffCheck), Key: "<esc>", Label: "back", shown: on(ScreenHandOffCheck)},

	{ID: AnswerChosen, Keys: []string{"enter"}, Screens: on(ScreenQuestions), Key: "enter", Label: "answer", shown: on(ScreenQuestions)},
	{
		ID: WithdrawCarried, Keys: []string{"d", "x"}, Screens: on(ScreenQuestions), Key: "d", Label: "withdraw carried over",
		shown: on(ScreenQuestions), when: func(c Context) bool { return c.CarriedOver },
	},
	{ID: CloseQuestions, Keys: []string{"esc", "q", "a"}, Screens: on(ScreenQuestions), Key: "<esc>", Label: "back", shown: on(ScreenQuestions)},

	// Only y and n (or esc) answer the y/n: every other key is ignored, so a
	// stray press neither deletes nor leaks through to the screen under it.
	{ID: Confirm, Keys: []string{"y"}, Screens: on(ScreenConfirm), Key: "y", Label: "yes", shown: on(ScreenConfirm)},
	{ID: Decline, Keys: []string{"n", "esc"}, Screens: on(ScreenConfirm), Key: "n", Label: "no", shown: on(ScreenConfirm)},

	{
		ID: ReviewRevision, Keys: []string{"enter"}, Screens: on(ScreenDone), Key: "enter", Label: "review revision",
		shown: on(ScreenDone), when: func(c Context) bool { return c.Revision },
	},
	{
		ID: Resume, Keys: []string{"r"}, Screens: append(slices.Clone(reviewing), ScreenDone), Key: "r", Label: "resume",
		shown: on(ScreenDone), when: func(c Context) bool { return !c.Revision },
	},

	{
		ID: Back, Keys: []string{"left"}, Screens: reviewing, Global: true, Key: "←", Label: "go to Step",
		shown: twoRows, when: func(c Context) bool { return c.Steps > 1 },
	},
	{ID: LeaveConclusion, Keys: []string{"left", "esc"}, Screens: on(ScreenConclusion), Key: "←", Label: "back", shown: on(ScreenConclusion)},
	{ID: Advance, Keys: []string{"right"}, Screens: reviewing, Global: true, Key: "→", Label: "go to Step", shown: twoRows},
	{
		// Labeled with the real Chapter count. Chapters past 9 have no digit.
		ID: Chapter, Keys: digits, Screens: reviewing, Global: true,
		shown: twoRows, when: func(c Context) bool { return c.Chapters > 0 },
		varies: func(c Context) (string, string) {
			if c.Chapters == 1 {
				return "1", "go to Chapter"
			}
			return fmt.Sprintf("1-%d", min(c.Chapters, 9)), "go to Chapter"
		},
	},
	{
		ID: Overview, Keys: []string{"g"}, Screens: append(slices.Clone(reviewing), ScreenConclusion), Global: true,
		Key: "g", Label: "Overview", shown: append(slices.Clone(twoRows), ScreenConclusion),
	},
	{
		ID: List, Keys: []string{"l", "L"}, Screens: append(slices.Clone(reviewing), ScreenConclusion), Global: true,
		Key: "l", Label: "list", shown: append(slices.Clone(twoRows), ScreenConclusion),
	},
	{
		ID: HandOff, Keys: []string{"h", "H"}, Screens: append(slices.Clone(reviewing), ScreenConclusion), Global: true,
		Key: "h", Label: "hand off", shown: append(slices.Clone(twoRows), ScreenConclusion),
	},
	{
		ID: Inbox, Keys: []string{"i"}, Screens: everywhereButNote, Global: true, Key: "i", Label: "inbox",
		TUIOnly: true, shown: append(slices.Clone(twoRows), ScreenConclusion, ScreenDone),
	},
	{
		// Labeled as an action, so it cannot be read as a third view beside
		// "show source" and "show formatted".
		ID: OpenPage, Keys: []string{"p"}, Screens: everywhereButNote, Global: true, Key: "p", Label: "open in browser",
		TUIOnly: true, shown: append(slices.Clone(twoRows), ScreenConclusion), when: func(c Context) bool { return c.Page },
	},
	{
		ID: Exit, Keys: []string{"q"}, Screens: append(slices.Clone(reviewing), ScreenConclusion, ScreenDone), Global: true,
		Key: "q", Label: "exit", TUIOnly: true, shown: append(slices.Clone(reviewing), ScreenConclusion, ScreenDone),
	},
	{
		ID: Interrupt, Keys: []string{"ctrl+c"}, Screens: append(slices.Clone(reviewing), ScreenConclusion, ScreenHandOffCheck, ScreenDone),
		TUIOnly: true,
	},
}
