package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/probertson/diff-by-numbers/internal/config"
	"github.com/probertson/diff-by-numbers/internal/cursor"
	"github.com/probertson/diff-by-numbers/internal/daemon"
	"github.com/probertson/diff-by-numbers/internal/present"
)

// fileLabel names a file for a Step header or manifest. When a Round spans
// more than one repository the file alone is ambiguous, so it is prefixed with
// the repository's base name; with a single repository that would be noise.
func fileLabel(repository, file string, showRepo bool) string {
	if showRepo {
		return "[" + filepath.Base(repository) + "] " + file
	}
	return file
}

// stepCursor is the cursor over a Step's pane (package cursor, which decides
// where it can stop and how it moves) with what only the TUI draws by: the
// Acknowledgements' expansions as the daemon sent them, and where a tall block
// is scrolled to or the window held. It is rebuilt whenever the Step or an
// expansion changes.
type stepCursor struct {
	cursor.Cursor
	expanded map[int][]daemon.ExcerptWire
	// scroll is how many rows of the cursor's block are scrolled past, when the
	// block is taller than the pane and is being paged through.
	scroll int
	// held keeps the cursor's first row on screen row heldRow of the pane, rather
	// than centering the window on it, until the cursor moves: switching a
	// Document's view keeps the text being read where the eye already is.
	held    bool
	heldRow int
}

// newStepCursor lays out a Step's pane, its Documents formatted or, with
// source, as their source lines. expanded holds the Excerpts of each
// Acknowledgement the Reviewer has expanded, by index; an absent one is
// collapsed to its stop.
func newStepCursor(step *daemon.StepWire, expanded map[int][]daemon.ExcerptWire, source bool) stepCursor {
	opened := map[int][]cursor.Excerpt{}
	for k, excerpts := range expanded {
		opened[k] = []cursor.Excerpt{}
		for _, excerpt := range excerpts {
			opened[k] = append(opened[k], excerpt.CursorExcerpt())
		}
	}
	return stepCursor{Cursor: cursor.New(step.CursorStep(), opened, source), expanded: expanded}
}

// excerptOf is the Excerpt a row lies in: one of the Step's own, or one of an
// Acknowledgement's expansion.
func (c stepCursor) excerptOf(step *daemon.StepWire, line cursor.Row) daemon.ExcerptWire {
	if line.Ack >= 0 {
		return c.expanded[line.Ack][line.Excerpt]
	}
	return step.Excerpts[line.Excerpt]
}

// move steps the cursor by delta rows (cursor.Cursor.Move), reporting whether
// a live selection's Excerpt blocked it. Once the cursor has moved, the block
// it is on starts from its top and the window is no longer held.
func (c *stepCursor) move(delta int) (blocked bool) {
	was := c.At()
	blocked = c.Move(delta)
	c.moved(was)
	return blocked
}

// extend grows the selection by moving the cursor (cursor.Cursor.Extend), as
// move does.
func (c *stepCursor) extend(delta int) (blocked bool) {
	was := c.At()
	blocked = c.Extend(delta)
	c.moved(was)
	return blocked
}

func (c *stepCursor) moved(was int) {
	if c.At() != was {
		c.scroll = 0
		c.held = false
	}
}

// lineSide is the side a rendered row belongs to: its own, since a new-side
// Excerpt's lines are a unified diff mixing the after-side with the before-side it
// replaced. It falls back to the Excerpt's side for a line that carries none.
func lineSide(line daemon.LineWire, excerpt daemon.ExcerptWire) string {
	if line.Side != "" {
		return line.Side
	}
	return excerpt.Side
}

var (
	caretSt      = lipgloss.NewStyle().Bold(true).Foreground(accent)                                         // the moving cursor
	selSt        = lipgloss.NewStyle().Background(lipgloss.AdaptiveColor{Light: "#cfe6ff", Dark: "#0a3550"}) // an active selection range
	commentColor = lipgloss.AdaptiveColor{Light: "#8a6d00", Dark: "#ffd787"}                                 // a line carrying a Comment
)

// rowStyle composes the signals of a code row: colour says the line carries a
// Comment, weight says it is the cursor line, and a dim colour says it is
// unchanged reference context. Comment colour and cursor weight compose — a
// commented cursor line is yellow AND bold — so the cursor never hides that a
// line is commented. The dim is the lowest-priority layer: a reference row is
// dimmed only when it is neither commented nor the cursor (and the caller's
// selection background, drawn separately, overrides it too), so context recedes
// without ever hiding a Comment, the cursor, or a selection.
func rowStyle(commented, cursor, reference bool) lipgloss.Style {
	style := lipgloss.NewStyle()
	if commented {
		style = style.Foreground(commentColor)
	} else if reference && !cursor {
		style = style.Foreground(subtle)
	}
	if cursor {
		style = style.Bold(true)
	}
	return style
}

// truncateTo clips a plain (ANSI-free) string to w cells, marking the cut with an
// ellipsis. Code lines are truncated rather than wrapped: a wrapped code line
// throws off the terminal's line accounting and garbles the frame.
func truncateTo(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return ansi.Truncate(s, w, "…")
}

// cells is how many terminal cells r draws: a wide rune takes two, a combining
// mark none. It measures as lipgloss.Width does, so a row cut to fit by cells
// fits the frame by the same count.
func cells(r []rune) int {
	return ansi.StringWidth(string(r))
}

// runesWithin reports how many leading runes of r fit in width cells. It sums
// rune by rune, which can overcount a cluster that draws narrower than its
// parts (an emoji joined by ZWJ) but never undercounts, so what it admits always
// fits. A zero-width rune after the last one that fits is admitted with it, so a
// combining mark stays on the row of the letter it sits on.
func runesWithin(r []rune, width int) int {
	used := 0
	for i, c := range r {
		used += ansi.StringWidth(string(c))
		if used > width {
			return i
		}
	}
	return len(r)
}

// leadingSpaces counts the spaces a line starts with, which is how far a
// continuation row hangs so it sits under the line's own first character rather
// than at the gutter edge. Tabs are expanded before this is called.
func leadingSpaces(s string) int {
	return len(s) - len(strings.TrimLeft(s, " "))
}

// wrapCode soft-wraps a plain (ANSI-free) line of code so the line under the
// cursor can be read in full where a single row would clip it. The first row
// gets first cells and every continuation gets rest, which is narrower by the
// hanging indent the caller will prepend. It caps the result at maxRows chunks;
// when the text overruns that cap the last chunk is truncated with an ellipsis
// exactly as a single clipped line is, so an enormous line cannot grow the pane
// without bound.
//
// Rows break on spaces only (#73). Code has no other reliable word boundary, and
// breaking inside an identifier is what made a wrapped line hard to read back
// against the original. A token with no room anywhere hard-breaks at the row
// edge rather than leaving a ragged gap first.
func wrapCode(s string, first, rest, maxRows int) []string {
	if first < 1 || rest < 1 || maxRows < 1 {
		return []string{truncateTo(s, first)}
	}
	r := []rune(s)
	if len(r) == 0 {
		return []string{""}
	}
	var chunks []string
	w := first
	for len(r) > 0 {
		if len(chunks)+1 == maxRows && cells(r) > w {
			// The last row allowed, with more text than fits: clip the remainder.
			return append(chunks, truncateTo(string(r), w))
		}
		n := runesForRow(r, w, rest)
		chunks = append(chunks, string(r[:n]))
		// A break landing inside a run of spaces — gofmt's end-of-line comment
		// alignment, say — would otherwise carry that padding onto the next row and
		// start it at an arbitrary column. Drop it: at a wrap point it is layout,
		// not content, and keeping it is what made the indent look random.
		r = r[skipSpaces(r, n):]
		w = rest
	}
	return chunks
}

// skipSpaces reports the first index at or after i that is not a space, or the
// length of r if there is none.
func skipSpaces(r []rune, i int) int {
	for i < len(r) && r[i] == ' ' {
		i++
	}
	return i
}

// runesForRow reports how many runes of r belong on a row width cells wide,
// given that the row after it is nextWidth cells wide. It prefers the last space
// that fits, and falls back to the row edge in the two cases where a space would
// not help: the token the break would push down is too long for the next row
// anyway and the row edge falls inside it, and the only space available is
// inside the line's own leading indent.
//
// Widths are cells and the result is runes; edge is where the two meet, the
// number of runes that fit the row. A rune wider than the whole row still
// takes it, overflowing by a cell, since leaving it would never make progress.
func runesForRow(r []rune, width, nextWidth int) int {
	if cells(r) <= width {
		return len(r)
	}
	edge := runesWithin(r, width)
	if edge == 0 {
		return 1
	}
	indent := skipSpaces(r, 0)
	brk := -1
	for i := edge; i > indent; i-- {
		if r[i] == ' ' {
			brk = i
			break
		}
	}
	if brk < 0 {
		// Either the row edge is inside a token, or the whole row is the line's own
		// indent — which the caller's hanging indent keeps narrower than the row.
		return edge
	}
	// Step back over the whole run of spaces, so the row does not end in padding.
	// The run cannot reach the indent, whose next rune is by definition not a space.
	for brk > 0 && r[brk-1] == ' ' {
		brk--
	}
	// The token that a break here would move down: if it will not fit on the next
	// row either, filling this one costs nothing and wastes no cells — but only
	// while the row edge falls inside the token. Where a run of alignment padding
	// pushes the token past the edge, filling would spend the row on blanks, so
	// the break stands and the token hard-breaks from the next row instead.
	start := skipSpaces(r, brk)
	end := start
	for end < len(r) && r[end] != ' ' {
		end++
	}
	if cells(r[start:end]) > nextWidth && edge > start {
		return edge
	}
	return brk
}

// paneInputs is what a Step's pane is drawn from: the Step and the cursor over
// it, the rows a Comment covers ("repository:file:side:line"), and the room and
// settings it is drawn with. ackCommentCounts counts the Comments raised in each
// Acknowledgement's files, so a point made in acknowledged code stays visible
// when it is collapsed. Prose (the agent's narration and a Document shown
// formatted) wraps at proseWidth where that is narrower than the pane (0 for no
// maximum); code keeps the pane's width.
type paneInputs struct {
	step *daemon.StepWire
	// chapter names the Step's Chapter by number and name, "" in a Round
	// without Chapters.
	chapter          string
	cur              stepCursor
	commented        map[string]bool
	ackCommentCounts []int
	width, height    int
	showRepo         bool
	wrapAll          bool
	proseWidth       int
}

// renderStep draws the Step with the cursor and selection, windowed to the
// pane's height so a long Step stays navigable, and every row clipped to its
// width so nothing overflows the terminal.
func renderStep(in paneInputs) string {
	step, cur := in.step, in.cur
	header := in.header()
	var b bytes.Buffer
	fmt.Fprint(&b, header)

	// Every Acknowledgement is a stop, so an empty pane means no Acknowledgements
	// and no code that could be read.
	if len(cur.Rows()) == 0 {
		fmt.Fprint(&b, "\n"+dimSt.Render("no readable code in this Step")+"\n")
		for _, e := range step.Excerpts {
			if e.Problem != "" {
				fmt.Fprint(&b, warnSt.Render("  "+e.File+": ")+e.Problem+"\n")
			}
		}
		return b.String()
	}

	pane := in.layout(header)
	rows, curFirst, curLast := pane.rows, pane.curFirst, pane.curLast
	showIndicators := pane.showIndicators
	start, end, sticky, tall := pane.window(cur)
	moreAbove, moreBelow := "", ""
	switch above := countLines(cur, rows[:start]); {
	case tall && start > curFirst:
		moreAbove = "  ↑ more of this block above"
	case above > 0:
		moreAbove = fmt.Sprintf("  ↑ %d more above", above)
	}
	switch below := countLines(cur, rows[end:]); {
	case tall && end <= curLast:
		moreBelow = "  ↓ more of this block below"
	case below > 0:
		moreBelow = fmt.Sprintf("  ↓ %d more below", below)
	}

	if showIndicators {
		// Blank at an edge, so the frame below does not shift as the cursor moves.
		if moreAbove != "" {
			moreAbove = dimSt.Render(moreAbove)
		}
		fmt.Fprint(&b, "\n"+moreAbove+"\n")
	}
	for _, header := range sticky {
		fmt.Fprint(&b, header+"\n")
	}
	for _, row := range rows[start:end] {
		fmt.Fprint(&b, row.text+"\n")
	}
	if showIndicators {
		if moreBelow != "" {
			moreBelow = dimSt.Render(moreBelow)
		}
		fmt.Fprint(&b, moreBelow+"\n")
	}
	return b.String()
}

// window is the part of the pane on screen: rows[start:end], below the sticky
// headers that give its top row context, and whether the cursor's block is
// taller than the pane and being paged through. The window is centred on the
// cursor unless the cursor is held on a screen row.
func (p stepPane) window(cur stepCursor) (start, end int, sticky []string, tall bool) {
	rows, curFirst, curLast, budget := p.rows, p.curFirst, p.curLast, p.budget
	cursorHeight := curLast - curFirst + 1
	showIndicators := p.showIndicators

	// Centre the window on the cursor, then make room for the headers that give
	// its top row context — the file it is in and, inside acknowledged code, the
	// Acknowledgement's claim — since the rows that drew them have scrolled off.
	start = curFirst
	if budget > cursorHeight {
		start = curFirst - (budget-cursorHeight)/2
	}
	if cur.held {
		start = p.heldStart(cur)
	}
	if start < 0 {
		start = 0
	}
	end = start + budget
	if cur.held {
		// The headers come out of the rows above the cursor, not the cursor's.
		end -= len(stickyHeaders(rows[start]))
	}
	if end > len(rows) {
		end = len(rows)
		start = end - budget
		if start < 0 {
			start = 0
		}
	}
	// The headers are taken afresh at the top of every pass and the loop only
	// ever leaves from there, so the headers drawn are always the ones for the
	// window's final top row. The pass limit is a backstop: each pass sheds the
	// rows its headers need, so the window is over budget again only if the
	// next top row has more headers than the last.
	for attempt := 0; ; attempt++ {
		sticky = stickyHeaders(rows[start])
		over := len(sticky) + (end - start) - budget
		if over <= 0 || attempt == 3 {
			break
		}
		cut := curFirst - start
		if cut > over {
			cut = over
		}
		start += cut
		end -= over - cut
		// Keep the cursor line in the window: all of it where the rows the headers
		// left stretch that far, and at least its first row where they do not. The
		// headers can eat the whole budget on a very short pane, so the floor is
		// what stops the window inverting.
		if want := min(curLast+1, start+budget-len(sticky), len(rows)); end < want {
			end = want
		}
		if end <= start {
			end = min(start+1, len(rows))
		}
	}
	// A scroll indicator already sets the pane off from the explanation, so a
	// spacer row right under it would be a wasted row: spend it on the next row.
	// A held cursor keeps its row instead.
	if !cur.held && showIndicators && len(sticky) == 0 && start < curFirst && rows[start].blank && len(stickyHeaders(rows[start+1])) == 0 {
		start++
		if end < len(rows) {
			end++
		}
	}

	// A block taller than the pane is paged through a page at a time (↓ and ↑
	// scroll it before they move on), so the window holds a page of it, and the
	// indicators say when there is more of the block itself.
	blockHeight, page, tall := p.tallBlock(cur)
	if tall {
		sticky = stickyHeaders(rows[curFirst])
		offset := cur.blockOffset(blockHeight, page)
		start, end = curFirst+offset, curFirst+offset+page
	}
	return start, end, sticky, tall
}

// heldStart is the first row of a window that draws the cursor on the screen
// row it is held on, counting the indicator and sticky header rows above it. The
// headers depend on the window's top row, so it settles in a few passes. Too
// close to the top of the pane there are not rows enough above the cursor, and
// the caller clamps it.
func (p stepPane) heldStart(cur stepCursor) int {
	top := 0
	if p.showIndicators {
		top = indicatorTop
	}
	cursorHeight := p.curLast - p.curFirst + 1
	above := min(max(cur.heldRow-top, 0), max(p.budget-cursorHeight, 0))
	start := p.curFirst - above
	for range 3 {
		headers := len(stickyHeaders(p.rows[max(start, 0)]))
		next := min(p.curFirst-(above-headers), p.curFirst)
		if next == start {
			break
		}
		start = next
	}
	return start
}

// cursorRow is the row of the pane, counted from the first row under the
// Step's header, that the cursor's first row is drawn on.
func (p stepPane) cursorRow(cur stepCursor) int {
	start, _, sticky, _ := p.window(cur)
	top := 0
	if p.showIndicators {
		top = indicatorTop
	}
	return max(top+len(sticky)+p.curFirst-start, 0)
}

// indicatorTop is the rows the scroll indicator above the pane takes: a spacer
// and the indicator itself.
const indicatorTop = 2

// header is what sits above a Step's pane: its name, the agent's narration
// and anything the Reviewer must not scroll past.
func (in paneInputs) header() string {
	step, width, showRepo := in.step, in.width, in.showRepo
	wrap := func(text string) string { return wrapTo(text, width) }
	prose := proseWidthFor(width, in.proseWidth)
	var b bytes.Buffer
	if in.chapter != "" {
		fmt.Fprint(&b, dimSt.Render(in.chapter)+"\n")
	}
	fmt.Fprint(&b, labelSt.Render(step.Name)+"\n\n"+wrapTo(step.Explanation, prose)+"\n")
	if step.OversizeJustification != "" {
		// The label goes on its own line above the wrapped justification. Inlining it
		// before the block pushed the first wrapped line past the width, and the text
		// was dropped when the terminal reflowed it.
		fmt.Fprint(&b, "\n"+warnSt.Render("oversized")+"\n"+wrapTo(step.OversizeJustification, prose)+"\n")
	}
	// Agent Questions come after the Explanation, which gives them their
	// context, and before the code, which the Reviewer would otherwise read the
	// question past (ADR-0017). The pane below is sized from what this header
	// leaves.
	if len(step.Questions) > 0 {
		fmt.Fprint(&b, "\n"+questionBlock(step.Questions, prose)+"\n")
	}

	// A file edited since the round was posted is still shown as posted, which is
	// what the explanation was written against, so the code stays and the
	// Reviewer is told. It sits up here, where it cannot scroll out of sight.
	if edited := filesChangedOnDisk(step.Excerpts, showRepo); len(edited) > 0 {
		fmt.Fprint(&b, "\n")
		for _, label := range edited {
			fmt.Fprint(&b, warnSt.Render(wrap(postedVersionWarning(label)))+"\n")
		}
	}
	return b.String()
}

// stepPane is a Step's pane laid out under its header: every row it draws, the
// rows the cursor's line or block takes, and how many rows the window gives
// them.
type stepPane struct {
	rows              []paneRow
	curFirst, curLast int
	budget            int
	showIndicators    bool
}

// tallBlock reports whether the cursor is on a block taller than one window of
// the pane, which ↓ and ↑ then page through; and if so how tall it is and how
// many of its rows a page shows, below the headers that stay on screen.
func (p stepPane) tallBlock(cur stepCursor) (height, page int, tall bool) {
	if cur.Current().Block == 0 {
		return 0, 0, false
	}
	height = p.curLast - p.curFirst + 1
	page = max(1, p.budget-len(stickyHeaders(p.rows[p.curFirst])))
	return height, page, height > page
}

// blockOffset is how many rows of the cursor's block, height rows tall, are
// scrolled past when a page shows page of them: its scroll, held to the block.
func (c stepCursor) blockOffset(height, page int) int {
	return min(max(c.scroll, 0), height-page)
}

// layout lays out a Step's pane in the rows its header leaves of the height.
// The cursor must have somewhere to be.
func (in paneInputs) layout(header string) stepPane {
	cur := in.cur
	// The pane gets whatever the fixed header (Step name and explanation) leaves.
	// The explanation wins ties: the pane can shrink to a single row, and the
	// Reviewer scrolls or enlarges the terminal, because the explanation is the
	// whole reason the Reviewer is here.
	available := in.height - lipgloss.Height(header)
	if available < 1 {
		available = 1
	}

	// The line under the cursor soft-wraps in place (#26): it is shown in full while
	// every other line stays one truncated row. Its wrapped height is capped at
	// roughly half the code area — with a small floor so even a short pane wraps
	// something — so one enormous line cannot crowd out all the surrounding context;
	// past the cap its last row ends in an ellipsis. The cursor line is reserved its
	// full (capped) height and is never clipped by the window: context shrinks to
	// make room, absorbed into the "more above/below" counts.
	wrapCap := available / 2
	if wrapCap < 3 {
		wrapCap = 3
	}
	if wrapCap > available {
		wrapCap = available
	}
	if in.wrapAll {
		// Every line wraps in full, so nothing is compared against a clipped tail
		// (#77). The half-pane cap existed to stop one line crowding out the rest;
		// with every line wrapping, the window is what keeps them in proportion.
		//
		// A line of code is still capped one row past the pane: the cursor moves by
		// source line, so no line can ever show more rows than the pane has, and the
		// row past it is what tells the window there is more below. (A Document's
		// block is not capped: the cursor pages through one taller than the pane.)
		// Without a cap a single generated line would be wrapped and styled in full
		// on every keystroke, for rows that could never be drawn.
		wrapCap = available + 1
	}
	rows := in.rows(wrapCap)

	curFirst, curLast := -1, -1
	for ri, row := range rows {
		if row.line == cur.At() {
			if curFirst < 0 {
				curFirst = ri
			}
			curLast = ri
		}
	}
	cursorHeight := curLast - curFirst + 1

	// When the pane does not all fit, reserve three rows for scroll indicators: a
	// spacer and the upward arrow above, the downward arrow below. They are always
	// present while scrolling (blank at an edge), so the body height stays constant
	// and the frame below does not shift as the cursor moves. They are reserved
	// only when the cursor line's full height plus the indicators fit, so a very
	// short terminal shows code rather than arrows and nothing.
	const indicatorRows = 3
	overflow := len(rows) > available
	// The cursor line is reserved its full height, so the window never clips it.
	// Once every line wraps (#77) a single line can be taller than the whole pane;
	// then it reserves what the pane has, is held to its first row, and the rest is
	// clipped behind the downward marker.
	reserved := cursorHeight
	if reserved > available {
		reserved = max(1, available-indicatorRows)
	}
	showIndicators := overflow && available >= reserved+indicatorRows
	budget := available
	if showIndicators {
		budget -= indicatorRows
	}
	if budget < reserved {
		budget = reserved
	}
	return stepPane{rows: rows, curFirst: curFirst, curLast: curLast, budget: budget, showIndicators: showIndicators}
}

// paneRow is one drawn row of a Step's pane, with what the windowing needs to
// know about it: the cursor line it draws (-1 for a spacer, header or manifest
// entry), and the headers that give it context, redrawn at the top of the window
// once the rows that drew them have scrolled off.
type paneRow struct {
	text  string
	line  int
	blank bool
	// fileHeader is the header of the file this row lies in; isFileHeader marks
	// the row that is that header.
	fileHeader   string
	isFileHeader bool
	// ackHeader is the header of the Acknowledgement this row lies in; isAckHeader
	// marks the row that is that header — its stop.
	ackHeader   string
	isAckHeader bool
}

// stickyHeaders are the headers to redraw above a window whose top row is row:
// the Acknowledgement first, since it is the outer context, then the file.
func stickyHeaders(row paneRow) []string {
	var out []string
	if row.ackHeader != "" && !row.isAckHeader {
		out = append(out, "  "+row.ackHeader)
	}
	if row.fileHeader != "" && !row.isFileHeader {
		out = append(out, row.fileHeader)
	}
	return out
}

// countLines counts the cursor lines drawn in rows — code and stops, not notes —
// for the "more above/below" indicators.
func countLines(cur stepCursor, rows []paneRow) int {
	seen := map[int]bool{}
	for _, row := range rows {
		if row.line >= 0 && !cur.Rows()[row.line].Kind.PassedOver() {
			seen[row.line] = true
		}
	}
	return len(seen)
}

// rows draws every row of a Step's pane, in order: the Step's own Excerpts,
// then each Acknowledgement — its stop, and then either its manifest or, expanded,
// the code it stands in for, drawn exactly as narrated code is.
func (in paneInputs) rows(wrapCap int) []paneRow {
	step, cur, commented, width, showRepo := in.step, in.cur, in.commented, in.width, in.showRepo
	var rows []paneRow
	// Every block's line range is padded to the widest, so its text lines up.
	labelWidth := 0
	for _, line := range cur.Rows() {
		if line.Block > 0 {
			labelWidth = max(labelWidth, ansi.StringWidth(blockLabel(line, cur.excerptOf(step, line))))
		}
	}
	decor := func(text, fileHeader, ackHeader string) {
		rows = append(rows, paneRow{text: text, line: -1, blank: text == "", fileHeader: fileHeader, ackHeader: ackHeader})
	}

	lastAck, lastExcerpt := -2, -2
	fileHeader, ackHeader := "", ""
	// A Document's file header names the heading path of the row it stands
	// over, so it changes within an Excerpt as the rows pass a heading.
	label, headerPath := "", []string(nil)
	headerOver := func(line cursor.Row) {
		if !slices.Equal(line.Path, headerPath) {
			headerPath = line.Path
			fileHeader = dimSt.Render(fileHeaderText(label, headerPath, width))
		}
	}
	// A Mermaid diagram is headed by a row saying its drawing is in the browser.
	hint := func(line cursor.Row) {
		if line.DiagramHint {
			decor(diagramHint(width), fileHeader, ackHeader)
		}
	}
	// warned records each expanded file already warned about, per Acknowledgement:
	// an expansion shows a file as several Excerpts, but one warning says it.
	type expandedFile struct {
		ack              int
		repository, file string
	}
	warned := map[expandedFile]bool{}
	for i, line := range cur.Rows() {
		if line.Kind == cursor.Stop {
			ack := step.Acknowledgements[line.Ack]
			commentCount := 0
			if line.Ack < len(in.ackCommentCounts) {
				commentCount = in.ackCommentCounts[line.Ack]
			}
			header, truncated := acknowledgementHeader(ack, commentCount, width)
			ackHeader, fileHeader = header, ""
			lastAck, lastExcerpt = line.Ack, -1
			decor("", "", "")
			caret := "  "
			if i == cur.At() {
				caret = caretSt.Render("▸ ")
			}
			rows = append(rows, paneRow{text: caret + header, line: i, ackHeader: header, isAckHeader: true})
			if truncated {
				// The stop had to clip the reason; the claim is what the Reviewer is
				// weighing, so it is shown in full just below.
				for _, row := range strings.Split(wrapIndented("    ", ack.Reason, width), "\n") {
					decor(dimSt.Render(row), "", header)
				}
			}
			if !cur.IsExpanded(line.Ack) {
				for _, row := range manifestRows(ack, showRepo) {
					decor(row, "", header)
				}
			}
			continue
		}

		if line.Ack < 0 {
			ackHeader = ""
		}
		if line.Ack != lastAck || line.Excerpt != lastExcerpt {
			e := cur.excerptOf(step, line)
			// No side in the header: a new-side Excerpt renders as a unified diff, so
			// the -/+ signs carry before/after per line, not the file header.
			label, headerPath = fileLabel(e.Repository, e.File, showRepo), line.Path
			fileHeader = dimSt.Render(fileHeaderText(label, headerPath, width))
			decor("", "", ackHeader)
			rows = append(rows, paneRow{text: fileHeader, line: -1, fileHeader: fileHeader, isFileHeader: true, ackHeader: ackHeader})
			lastAck, lastExcerpt = line.Ack, line.Excerpt
			// A narrated Step warns in its header; an expansion is opened deep in
			// the pane, so its warning goes with the code it is about.
			key := expandedFile{line.Ack, e.Repository, e.File}
			if line.Ack >= 0 && e.ChangedOnDisk && !warned[key] {
				warned[key] = true
				for _, row := range strings.Split(wrapIndented("    ", postedVersionWarning(fileLabel(e.Repository, e.File, showRepo)), width), "\n") {
					decor(warnSt.Render(row), fileHeader, ackHeader)
				}
			}
		}

		if line.Kind == cursor.Note || line.Kind == cursor.Signpost {
			hint(line)
			note := line.Text
			if line.Kind == cursor.Note {
				note = expansionNote(cur.excerptOf(step, line))
			}
			rows = append(rows, paneRow{
				text: "    " + dimSt.Render(note), line: i,
				fileHeader: fileHeader, ackHeader: ackHeader,
			})
			continue
		}
		excerpt := cur.excerptOf(step, line)
		if line.Block > 0 {
			// Blocks stand apart where the source sets them apart, with a blank line.
			if i > 0 {
				prev := cur.Rows()[i-1]
				if prev.Block > 0 && prev.SameExcerpt(line) && line.Rows[0] > prev.Rows[len(prev.Rows)-1]+1 {
					decor("", fileHeader, ackHeader)
				}
			}
			headerOver(line)
			hint(line)
			for _, text := range in.blockRows(i, excerpt, blockCommented(excerpt, line, commented), labelWidth) {
				rows = append(rows, paneRow{text: text, line: i, fileHeader: fileHeader, ackHeader: ackHeader})
			}
			continue
		}
		headerOver(line)
		hint(line)
		hasComment := commented[commentKey(excerpt.Repository, excerpt.File, line.Side, line.Number)]
		draw := codeRows
		if cur.Source() && len(excerpt.Blocks) > 0 {
			draw = sourceRows
		}
		for _, text := range draw(cur, i, hasComment, width, wrapCap, in.wrapAll) {
			rows = append(rows, paneRow{text: text, line: i, fileHeader: fileHeader, ackHeader: ackHeader})
		}
	}
	return rows
}

// blockCommented reports whether a Comment covers any row of a block.
func blockCommented(excerpt daemon.ExcerptWire, line cursor.Row, commented map[string]bool) bool {
	for _, ref := range blockRefs(line, excerpt) {
		if commented[commentKey(excerpt.Repository, excerpt.File, ref.Side, ref.Line)] {
			return true
		}
	}
	return false
}

// codeRows draws one line of code: a single truncated row, or — under the cursor,
// or on every line once wrapAll is on (#77) — the line soft-wrapped in place
// (#26) so its tail is readable without scrolling, capped at wrapCap rows.
//
// A changed line is tinted across the whole row, gutter included, green for an
// addition and red for a removal, with the words the edit removed or added on
// a stronger tint of the same colour (#81, #125). Each
// signal keeps its own channel, so they compose: a Comment is the foreground, the
// cursor is bold, and a selection's blue replaces every tint while it lasts.
func codeRows(cur stepCursor, i int, hasComment bool, width, wrapCap int, wrapAll bool) []string {
	line := cur.Rows()[i]
	sign := " "
	if line.Changed {
		sign = "+"
		if present.RemovedSide(line.Side) {
			sign = "-"
		}
	}
	note := " "
	if hasComment {
		note = "✎"
	}
	runes, changedRunes := expandTabs(line.Text, line.Emphasis) // tabs display wider than one cell
	gutter := fmt.Sprintf("%s%s %5d │ ", note, sign, line.Number)
	isCursor := i == cur.At()
	room := width - 2 // leave room for the caret
	rows := wrapLine(runes, gutter, room, wrapCap, isCursor || wrapAll)

	// The caret marks only the first row; cursor, Comment, tint and selection
	// styling span every row so the wrapped line reads as one unit.
	selected := cur.Selecting() && cur.InSelection(i)
	base := rowStyle(hasComment, isCursor, !line.Changed)
	tint, emphasis, signColour := tintsFor(line)
	out := make([]string, 0, len(rows))
	for ri, row := range rows {
		caret := "  "
		if isCursor && ri == 0 {
			caret = caretSt.Render("▸ ")
		}
		if selected {
			out = append(out, caret+selSt.Render(row.prefix+row.chunk))
			continue
		}
		if !line.Changed {
			out = append(out, caret+base.Render(row.prefix+row.chunk))
			continue
		}
		tinted := base.Background(tint)
		if row.plain {
			out = append(out, caret+tinted.Render(row.chunk))
			continue
		}
		var b strings.Builder
		b.WriteString(tintedPrefix(row.prefix, tinted, sign, signColour))
		chunk := []rune(row.chunk)
		// A clipped row ends in an ellipsis standing in for what was cut, which
		// is not a rune of the code and takes no emphasis of its own.
		clipped := string(runes[row.start:min(row.start+len(chunk), len(runes))]) != row.chunk
		changedAt := func(i int) bool {
			if clipped && i == len(chunk)-1 {
				return false
			}
			return emphasisAt(changedRunes, row.start+i)
		}
		for from := 0; from < len(chunk); {
			on := changedAt(from)
			to := from + 1
			for to < len(chunk) && changedAt(to) == on {
				to++
			}
			style := tinted
			if on {
				style = style.Background(emphasis)
			}
			b.WriteString(style.Render(string(chunk[from:to])))
			from = to
		}
		// The tint runs to the edge of the pane, so a changed line reads as a
		// band rather than as highlighted text of whatever length it has.
		if pad := room - lipgloss.Width(row.prefix+row.chunk); pad > 0 {
			b.WriteString(tinted.Render(strings.Repeat(" ", pad)))
		}
		out = append(out, caret+b.String())
	}
	return out
}

// wrapped is one drawn row of a line of code: the gutter, or on a continuation
// row the hanging indent, and the chunk of the line it shows.
type wrapped struct {
	prefix string
	chunk  string
	start  int // where chunk begins among the line's runes
	// plain is a row too narrow for the gutter and any code, clipped as a
	// whole: its runes no longer line up with the code's, so nothing in it
	// is emphasised.
	plain bool
}

// wrapLine lays a line out behind its gutter in room cells: one truncated row,
// or with wrap the whole line soft-wrapped, capped at wrapCap rows.
func wrapLine(runes []rune, gutter string, room, wrapCap int, wrap bool) []wrapped {
	text := string(runes)
	textWidth := room - lipgloss.Width(gutter)
	if textWidth < 1 {
		return []wrapped{{chunk: truncateTo(gutter+text, room), plain: true}}
	}
	rows := []wrapped{{prefix: gutter, chunk: truncateTo(text, textWidth)}}
	if !wrap {
		return rows
	}
	// Continuation rows carry a blank gutter — the missing line number is itself
	// the continuation signal — plus a hanging indent, so they sit under the
	// line's own first character and a wrapped statement reads as one indented
	// block. The hang is capped at half the code column: a deeply nested line
	// would otherwise wrap into a sliver narrower than the indent in front of it.
	hang := leadingSpaces(text)
	if limit := textWidth / 2; hang > limit {
		hang = limit
	}
	restWidth := textWidth - hang
	if restWidth < 1 {
		return rows
	}
	chunks := wrapCode(text, textWidth, restWidth, wrapCap)
	if len(chunks) == 1 {
		return rows
	}
	indent := strings.Repeat(" ", lipgloss.Width(gutter)+hang)
	starts := chunkStarts(runes, chunks)
	rows = rows[:0]
	for ci, chunk := range chunks {
		prefix := indent
		if ci == 0 {
			prefix = gutter
		}
		rows = append(rows, wrapped{prefix: prefix, chunk: chunk, start: starts[ci]})
	}
	return rows
}

// The diff's tints: one for a changed row, and a stronger one of the same colour
// for the words that changed within it, on light and dark backgrounds. These are
// the medium preset (#81's palette B), the default; useColours replaces them with the Reviewer's
// settings before the TUI draws anything.
var (
	addTint     = lipgloss.AdaptiveColor{Light: "#e3f5e3", Dark: "#213a21"}
	addEmphasis = lipgloss.AdaptiveColor{Light: "#abe2ab", Dark: "#2f6b2f"}
	delTint     = lipgloss.AdaptiveColor{Light: "#fae3e3", Dark: "#3f2222"}
	delEmphasis = lipgloss.AdaptiveColor{Light: "#f0a8a8", Dark: "#7a2f2f"}
)

// useColours applies the Reviewer's colour settings. They are package state
// rather than threaded through every draw, because lipgloss's own background
// answer — which background setting overrides — already is: both are fixed
// for the life of the process.
func useColours(background config.TerminalBackground, diff config.DiffColours) {
	switch background {
	case config.BackgroundDark:
		lipgloss.SetHasDarkBackground(true)
	case config.BackgroundLight:
		lipgloss.SetHasDarkBackground(false)
	}
	adaptive := func(light, dark config.Setting[string]) lipgloss.AdaptiveColor {
		return lipgloss.AdaptiveColor{Light: light.Value, Dark: dark.Value}
	}
	addTint = adaptive(diff.Light.AddedLine, diff.Dark.AddedLine)
	addEmphasis = adaptive(diff.Light.AddedChange, diff.Dark.AddedChange)
	delTint = adaptive(diff.Light.RemovedLine, diff.Dark.RemovedLine)
	delEmphasis = adaptive(diff.Light.RemovedChange, diff.Dark.RemovedChange)
}

// tintsFor is a changed line's row tint, the stronger tint for the words that
// changed in it, and the colour of its sign — each decided by the one question
// of whether the row is a removal.
func tintsFor(line cursor.Row) (lipgloss.AdaptiveColor, lipgloss.AdaptiveColor, lipgloss.AdaptiveColor) {
	if present.RemovedSide(line.Side) {
		return delTint, delEmphasis, delColour
	}
	return addTint, addEmphasis, addColour
}

// tintedPrefix draws a changed row's gutter on its tint, with the sign in its own
// colour — the backup for a Reviewer who cannot tell the tints apart. A
// continuation row's prefix is only indent, and is tinted plain.
func tintedPrefix(prefix string, tinted lipgloss.Style, sign string, colour lipgloss.AdaptiveColor) string {
	at := strings.Index(prefix, sign)
	if sign == " " || at < 0 {
		return tinted.Render(prefix)
	}
	return tinted.Render(prefix[:at]) + tinted.Foreground(colour).Render(sign) + tinted.Render(prefix[at+len(sign):])
}

// expandTabs widens each tab to four spaces, carrying with every rune whether it
// lies in a changed range — the ranges count runes of the text as it stands, and
// a tab ahead of them would otherwise shift every one of them.
func expandTabs(text string, emphasis [][2]int) ([]rune, []bool) {
	var runes []rune
	var flags []bool
	for i, r := range []rune(text) {
		on := false
		for _, span := range emphasis {
			if i >= span[0] && i < span[1] {
				on = true
				break
			}
		}
		if r == '\t' {
			for range 4 {
				runes, flags = append(runes, ' '), append(flags, on)
			}
			continue
		}
		runes, flags = append(runes, r), append(flags, on)
	}
	return runes, flags
}

// emphasisAt reports whether the rune at i is emphasised; past the end, as for
// the ellipsis a clipped row ends with, it is not.
func emphasisAt(flags []bool, i int) bool { return i >= 0 && i < len(flags) && flags[i] }

// chunkStarts says where each row of a wrapped line begins among its runes, so
// what is known about a rune follows it onto whichever row it lands on. It
// retraces wrapCode, which drops the spaces at each break.
func chunkStarts(runes []rune, chunks []string) []int {
	starts := make([]int, len(chunks))
	at := 0
	for i, chunk := range chunks {
		if i > 0 {
			at = skipSpaces(runes, at)
		}
		starts[i] = at
		at += len([]rune(chunk))
	}
	return starts
}

// acknowledgementHeader is an Acknowledgement's one-row header — its stop, and
// the sticky header over its expanded code: the claim, how much it covers, and
// any Comment raised in it. The reason is clipped to fit the row, and
// truncated reports whether it was.
func acknowledgementHeader(ack daemon.AcknowledgementWire, commentCount, width int) (string, bool) {
	const label = "Acknowledged"
	size := " · " + pluralize(len(ack.Entries), "file")
	raised := ""
	if commentCount > 0 {
		raised = " · " + pluralize(commentCount, "Comment")
	}
	room := width - 2 - len([]rune(label+" — "+size+raised))
	if room < 8 {
		room = 8
	}
	reason := truncateTo(ack.Reason, room)
	header := labelSt.Render(label) + dimSt.Render(" — "+reason+size)
	if raised != "" {
		header += lipgloss.NewStyle().Foreground(commentColor).Render(raised)
	}
	return header, reason != ack.Reason
}

// wrapIndented wraps text to width with every row indented.
func wrapIndented(indent, text string, width int) string {
	if width <= len(indent)+1 {
		return indent + text
	}
	wrapped := lipgloss.NewStyle().Width(width - len(indent)).Render(text)
	return indent + strings.ReplaceAll(wrapped, "\n", "\n"+indent)
}

// manifestRows draws a collapsed Acknowledgement's manifest: the files it stands
// in for, with the size of what it skips — so a bulk claim is never invisible.
// Files are grouped by what git saw happen to them, so a mixed Acknowledgement
// reads as "these were regenerated, that one is binary" at a glance.
func manifestRows(ack daemon.AcknowledgementWire, showRepo bool) []string {
	groups := []struct{ change, label string }{
		{"modified", "modified"},
		{"added", "added"},
		{"removed", "removed"},
		{"rename", "renamed"},
		{"mode", "mode change"},
		{"binary", "binary"},
	}
	var rows []string
	for _, g := range groups {
		var entries []daemon.AcknowledgedFileWire
		for _, entry := range ack.Entries {
			if entry.Change == g.change {
				entries = append(entries, entry)
			}
		}
		if len(entries) == 0 {
			continue
		}
		rows = append(rows, "    "+dimSt.Render(g.label))
		for _, entry := range entries {
			rows = append(rows, "      "+dimSt.Render("• "+fileLabel(entry.Repository, entry.File, showRepo)+manifestSuffix(entry)))
		}
	}
	return rows
}

// manifestSuffix is the trailing detail for a manifest entry: a line count for a
// text file, or the extra detail of an Opaque Change beyond its group label.
func manifestSuffix(entry daemon.AcknowledgedFileWire) string {
	if entry.Opaque != "" {
		if entry.OpaqueDetail != "" && entry.OpaqueDetail != "binary file" {
			return "  ·  " + entry.OpaqueDetail
		}
		return ""
	}
	return "  ·  " + pluralize(entry.ChangedLines, "line")
}

// filesChangedOnDisk names each file among a Step's Excerpts that has been
// edited since the round was posted, once, in the order the Step first shows it.
func filesChangedOnDisk(excerpts []daemon.ExcerptWire, showRepo bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range excerpts {
		label := fileLabel(e.Repository, e.File, showRepo)
		if !e.ChangedOnDisk || seen[label] {
			continue
		}
		seen[label] = true
		out = append(out, label)
	}
	return out
}

// postedVersionWarning tells the Reviewer the code in front of them is the
// version the round was posted with, not what is on disk now.
func postedVersionWarning(label string) string {
	return "⚠ " + label + " has changed on disk since this round was posted — you're seeing the posted version"
}

// expansionNote says why an expanded file shows no code: an Opaque Change has no
// lines (it carries no side), and anything else could not be read.
func expansionNote(e daemon.ExcerptWire) string {
	if e.Side == "" {
		return parenthetical(e.Problem, "opaque change")
	}
	return "could not be read: " + e.Problem
}

// parenthetical returns the text between the first "(" and ")" in s, or fallback
// if there is none — used to pull "binary file" out of an Opaque Change's note.
func parenthetical(s, fallback string) string {
	open := strings.IndexByte(s, '(')
	if open < 0 {
		return fallback
	}
	close := strings.IndexByte(s[open:], ')')
	if close < 0 {
		return fallback
	}
	return s[open+1 : open+close]
}

// composeAnchor asks the daemon for the paste-ready Anchor text of a selection.
func (c client) composeAnchor(run cursor.Run) (string, bool) {
	body, err := json.Marshal(anchorBody(run))
	if err != nil {
		return "", false
	}
	response, err := http.Post(c.url("/anchor"), "application/json", bytes.NewReader(body))
	if err != nil {
		return "", false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", false
	}
	text, err := io.ReadAll(response.Body)
	if err != nil {
		return "", false
	}
	return string(text), true
}
