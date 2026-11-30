// Package cursor is the Reviewer's cursor over a Step: where it can stop, how
// it moves, and how a selection grows within one Excerpt. The TUI runs it as
// the Reviewer presses keys, and the daemon runs the same rules for the Browser
// App, so the two can never disagree about where a key leaves the cursor.
//
// It decides nothing about drawing. A row it knows of carries what a surface
// needs to draw it (its text, its heading path), but how tall a row is, what is
// on screen and how a block scrolls are each surface's own. It depends on no
// surface and on no wire type: the daemon, which owns those, turns a Step into
// this package's Step.
package cursor

import "strings"

// Step is what the cursor needs of a Step: its Excerpts, and how many
// Acknowledgements follow them.
type Step struct {
	Excerpts         []Excerpt
	Acknowledgements int
}

// Excerpt is what the cursor needs of an Excerpt: its rows, and a Document's
// blocks, which its rows name.
type Excerpt struct {
	Lines  []Line
	Blocks []Block
	// DiagramFile says the Excerpt is of a Mermaid diagram file, which is code.
	DiagramFile bool
}

// Line is one rendered row of an Excerpt.
type Line struct {
	Number int
	// Side is the row's own side, never empty: a new-side Excerpt's rows are a
	// unified diff mixing the after-side with the before-side it replaced.
	Side    string
	Text    string
	Changed bool
	// Signpost marks a row that stands where a before-side would go: drawn, but
	// not code.
	Signpost bool
	// Emphasis is the [start, end) rune ranges of Text that its edit removed or
	// added (#81, #125).
	Emphasis [][2]int
	// Block is the block of a Document Excerpt the row belongs to, from 1; 0 for
	// a row in none.
	Block int
	// Path is the row's heading path, as dbn gives it (#145).
	Path []string
}

// Block is one block of a Document Excerpt.
type Block struct {
	Side string
	Path []string
	// Code says the block is a code block, and Diagram that it is a Mermaid
	// diagram: a code block that is drawn as a picture, not read as code.
	Code, Diagram bool
}

// isFence reports whether a line of a code block is one of its fences: three
// or more backticks or tildes, inside any block quote the block is in.
func isFence(text string) bool {
	text = strings.TrimLeft(text, " \t>")
	return strings.HasPrefix(text, "```") || strings.HasPrefix(text, "~~~")
}

// codeBlock reports whether block b of a Document Excerpt is a code block read
// as code: any but a diagram.
func (e Excerpt) codeBlock(b int) bool {
	return b > 0 && b <= len(e.Blocks) && e.Blocks[b-1].Code && !e.Blocks[b-1].Diagram
}

// diagramBlock reports whether block b (from 1) of a Document Excerpt is a
// Mermaid diagram.
func (e Excerpt) diagramBlock(b int) bool {
	return b > 0 && b <= len(e.Blocks) && e.Blocks[b-1].Diagram
}

// Kind says what a row of a Step's pane is to the cursor.
type Kind int

const (
	// Code is a line of code: selectable, commentable, anchorable.
	Code Kind = iota
	// Stop is an Acknowledgement's header row: the cursor rests on it to expand
	// or collapse the Acknowledgement, but there is no code to select.
	Stop
	// Note stands for an expanded file with no lines to show — an Opaque
	// Change, or code that could not be read. It is drawn so nothing the
	// Acknowledgement claims goes unseen, but the cursor never lands on it.
	Note
	// Signpost stands where a before-side would go, saying which Steps draw it
	// instead. Like a note it is drawn but is not code: the cursor passes over
	// it, and nothing can be selected, copied or commented from it.
	Signpost
	// Fence is a fence of a Document's code block, read a line at a time: it
	// is drawn as a line of the block, but it is markup rather than code, so
	// the cursor passes over it.
	Fence
)

// PassedOver reports whether the cursor skips a row rather than resting on it.
// Each such kind is drawn — nothing goes unseen — but none is a place in the
// code, so stopping on one would offer the Reviewer actions it cannot perform.
func (k Kind) PassedOver() bool { return k == Note || k == Signpost || k == Fence }

// Row is one row of a Step's pane the cursor knows about: a code line, an
// Acknowledgement's stop, or a note in an expansion. Ack is the Acknowledgement
// it belongs to, or -1 for the Step's own Excerpts; Excerpt then indexes the
// Step's Excerpts or that Acknowledgement's expansion. Selection works within a
// single Excerpt.
type Row struct {
	Kind    Kind
	Ack     int
	Excerpt int
	Number  int
	Side    string
	Text    string
	Changed bool
	// Emphasis is the [start, end) rune ranges of this row's text that its edit
	// removed or added (#81, #125).
	Emphasis [][2]int
	// Block is, for a stop on a whole block of a Document Excerpt, the block's
	// number among the Excerpt's Blocks (from 1), and Rows the indexes of its
	// rows among the Excerpt's Lines; Number and Side are then its first row's,
	// and LastRow its last row's. A line of code has Block 0.
	Block   int
	Rows    []int
	LastRow RowRef
	// CodeLine marks a stop on one line of a Document's code block, which is
	// read as code is, a line at a time: its Block is the code block's, and
	// Rows that line's, with any lines an edit replaced above it.
	CodeLine bool
	// InBlock is, for a line of a Document shown as source, the block it
	// belongs to, so the cursor can go from the line to its block when the
	// Document is formatted again. A blank line between blocks belongs to the
	// one above it, which it ends.
	InBlock int
	// Path is the heading path the Excerpt's file header names over this row,
	// as dbn gives it: a block's own, or a line's (#145). Code has none.
	Path []string
	// DiagramHint reports whether this is where a Mermaid diagram begins, so the
	// row saying its drawing is in the browser is drawn above it: a diagram
	// block's stop, or its first line shown as source, or the first row of an
	// Excerpt of a diagram file.
	DiagramHint bool
}

// SameExcerpt reports whether two rows lie in the same Excerpt — a narrated one,
// or one of an Acknowledgement's expansion.
func (r Row) SameExcerpt(other Row) bool {
	return r.Ack == other.Ack && r.Excerpt == other.Excerpt
}

// SameSpot reports whether two rows are the same place in the Step, by identity
// rather than index: expanding or collapsing an Acknowledgement shifts every
// index after it, but not what a row is.
func (r Row) SameSpot(other Row) bool {
	return r.Kind == other.Kind && r.Ack == other.Ack && r.Excerpt == other.Excerpt &&
		r.Side == other.Side && r.Number == other.Number
}

// RowRef names one rendered row by the side it belongs to and its line number on
// that side — what the daemon needs to find it again among the Excerpt's rows.
type RowRef struct {
	Side string
	Line int
}

// Run is the run of rendered rows the Reviewer has selected: the Excerpt it
// lies in, the row at each end, and how many rows it spans. The rows between
// the ends are deliberately not named here — the daemon owns the order they are
// in, and re-deriving it here would be a second copy of that knowledge.
//
// A run of a formatted Document's blocks names the first row of the block at
// each end, and Blocks counts them; it is 0 for a run of lines.
type Run struct {
	Ack        int // the Acknowledgement whose expansion it lies in, or -1
	Excerpt    int
	Start, End RowRef
	Rows       int
	Blocks     int
}

// Cursor holds the cursor and selection over a Step's pane: its own code, then
// each Acknowledgement's stop followed, when expanded, by the code it stands in
// for. It is rebuilt whenever the Step or an expansion changes.
type Cursor struct {
	rows     []Row
	at       int // index into rows
	sel      int // selection start index, or -1 for none
	expanded map[int]bool
	// source reports whether the pane shows each Document's source rather than
	// formatting it, so the cursor stops on its lines rather than its blocks.
	source bool
}

// New lays out a Step's pane, its Documents formatted or, with source, as
// their source lines. expanded holds the Excerpts of each Acknowledgement the
// Reviewer has expanded, by index; an absent one is collapsed to its stop.
func New(step Step, expanded map[int][]Excerpt, source bool) Cursor {
	var rows []Row
	for ei, excerpt := range step.Excerpts {
		rows = append(rows, stopsIn(excerpt, -1, ei, source)...)
	}
	open := map[int]bool{}
	for k := range step.Acknowledgements {
		rows = append(rows, Row{Kind: Stop, Ack: k, Excerpt: -1})
		excerpts, ok := expanded[k]
		open[k] = ok
		for ei, excerpt := range excerpts {
			if len(excerpt.Lines) == 0 {
				rows = append(rows, Row{Kind: Note, Ack: k, Excerpt: ei})
				continue
			}
			rows = append(rows, stopsIn(excerpt, k, ei, source)...)
		}
	}
	// A Step can open on a row the cursor may not rest on: a Step showing the
	// tail of a rewrite begins with the signpost saying where its before-side is.
	at := 0
	for at < len(rows) && rows[at].Kind.PassedOver() {
		at++
	}
	if at == len(rows) {
		at = 0
	}
	return Cursor{rows: rows, at: at, sel: -1, expanded: open, source: source}
}

// stopsIn is where the cursor stops in one Excerpt: on each line of code, or, in
// a Document, on each block, which is the unit prose is read in. The blank lines
// between blocks are no stop; a row of a Document in no block is a line. A
// Document shown as source stops on every line, as code does.
//
// A block's rows are one stop even where they are not together: the lines an
// edit replaced are drawn above the lines that replaced them, and a block an
// edit removed outright may sit between the two. A code block, other than a
// diagram, is code, so it stops on each of its lines (CodeLine), though not on
// its fences, which are markup rather than code.
func stopsIn(excerpt Excerpt, ack, ei int, source bool) []Row {
	var stops []Row
	stopOf := map[int]int{}     // by block
	hinted := map[int]bool{}    // diagram blocks already headed, shown as source
	replaced := map[int][]int{} // a code block's replaced rows, not yet given a line's stop
	// A code block none of whose own lines of code is shown is one stop, as any
	// block is.
	byLine := map[int]bool{}
	for _, line := range excerpt.Lines {
		if excerpt.codeBlock(line.Block) && !line.Signpost && line.Side == excerpt.Blocks[line.Block-1].Side && !isFence(line.Text) {
			byLine[line.Block] = true
		}
	}
	for i, line := range excerpt.Lines {
		if source && len(excerpt.Blocks) > 0 {
			stop := rowFor(line, ack, ei)
			stop.InBlock = blockNear(excerpt, i)
			if excerpt.diagramBlock(line.Block) && !hinted[line.Block] {
				hinted[line.Block], stop.DiagramHint = true, true
			}
			stops = append(stops, stop)
			continue
		}
		if len(excerpt.Blocks) == 0 || line.Block == 0 {
			if len(excerpt.Blocks) > 0 && strings.TrimSpace(line.Text) == "" {
				continue
			}
			stops = append(stops, rowFor(line, ack, ei))
			continue
		}
		last := RowRef{Side: line.Side, Line: line.Number}
		if byLine[line.Block] {
			block := excerpt.Blocks[line.Block-1]
			// The lines an edit replaced are drawn above the line after them,
			// whose stop they join.
			if line.Side != block.Side {
				replaced[line.Block] = append(replaced[line.Block], i)
				continue
			}
			// A fence is drawn as a line of the block, but the cursor passes
			// over it.
			if isFence(line.Text) {
				fence := rowFor(line, ack, ei)
				fence.Kind, fence.Block, fence.CodeLine, fence.LastRow, fence.Path = Fence, line.Block, true, last, block.Path
				fence.Rows = []int{i}
				stops = append(stops, fence)
				continue
			}
			stop := rowFor(line, ack, ei)
			stop.Block, stop.CodeLine, stop.LastRow, stop.Path = line.Block, true, last, block.Path
			stop.Rows = append(replaced[line.Block], i)
			delete(replaced, line.Block)
			stopOf[line.Block] = len(stops)
			stops = append(stops, stop)
			continue
		}
		if n, ok := stopOf[line.Block]; ok {
			stops[n].Rows = append(stops[n].Rows, i)
			stops[n].LastRow = last
			continue
		}
		stopOf[line.Block] = len(stops)
		stop := rowFor(line, ack, ei)
		stop.Block, stop.Rows, stop.LastRow = line.Block, []int{i}, last
		stop.DiagramHint = excerpt.diagramBlock(line.Block)
		if line.Block <= len(excerpt.Blocks) {
			// A block is headed by its own path, though a row an edit replaced
			// within it sits under the old headings.
			stop.Path = excerpt.Blocks[line.Block-1].Path
		}
		stops = append(stops, stop)
	}
	// Replaced lines with no line after them join the block's last line.
	for b, rows := range replaced {
		stops[stopOf[b]].Rows = append(stops[stopOf[b]].Rows, rows...)
	}
	// A diagram file is code, so it is headed where each of its Excerpts begins.
	if excerpt.DiagramFile && len(stops) > 0 {
		stops[0].DiagramHint = true
	}
	return stops
}

// blockNear is the block row i of a Document lies in or, for a row in none, the
// nearest block above it, or else below it; 0 when there are no blocks at all.
func blockNear(excerpt Excerpt, i int) int {
	for at := i; at >= 0; at-- {
		if b := excerpt.Lines[at].Block; b > 0 {
			return b
		}
	}
	for _, line := range excerpt.Lines[i:] {
		if line.Block > 0 {
			return line.Block
		}
	}
	return 0
}

// rowFor turns one rendered line into a cursor row, keeping a signpost out of
// the code kind so it cannot be selected or quoted as source.
func rowFor(line Line, ack, ei int) Row {
	kind := Code
	if line.Signpost {
		kind = Signpost
	}
	return Row{
		Kind: kind, Ack: ack, Excerpt: ei,
		Number: line.Number, Side: line.Side, Text: line.Text, Changed: line.Changed,
		Emphasis: line.Emphasis, Path: line.Path,
	}
}

// Rows are the rows of the Step's pane the cursor knows about, in order.
func (c Cursor) Rows() []Row { return c.rows }

// At is the index among Rows of the row the cursor is on.
func (c Cursor) At() int { return c.at }

// Current is the row the cursor is on. A Step with no rows has none.
func (c Cursor) Current() Row { return c.rows[c.at] }

// Source reports whether the cursor stops on each line of a Document's source
// rather than on its blocks.
func (c Cursor) Source() bool { return c.source }

// IsExpanded reports whether Acknowledgement k is showing its code.
func (c Cursor) IsExpanded(k int) bool { return c.expanded[k] }

// OnCode reports whether the cursor is on a line of code, the only row that can
// be selected, commented on or anchored.
func (c Cursor) OnCode() bool {
	return len(c.rows) > 0 && c.rows[c.at].Kind == Code
}

// Restore puts the cursor back on a remembered row. A row remembered in the
// other view of a Document finds its counterpart: a block its first line, and a
// line the block it lies in. A row inside an Acknowledgement that is no longer
// expanded falls back to that Acknowledgement's stop; a row that is gone
// altogether leaves the cursor where it is.
func (c *Cursor) Restore(spot Row) {
	for i, row := range c.rows {
		if row.SameSpot(spot) {
			c.at = i
			return
		}
	}
	if spot.InBlock > 0 {
		for i, row := range c.rows {
			if row.SameExcerpt(spot) && row.Block == spot.InBlock {
				c.at = i
				return
			}
		}
	}
	if spot.Ack < 0 {
		return
	}
	for i, row := range c.rows {
		if row.Kind == Stop && row.Ack == spot.Ack {
			c.at = i
			return
		}
	}
}

// EnterAcknowledgement puts the cursor on the first line of code in
// Acknowledgement k's expansion, which is where expanding it lands. An
// expansion with no code leaves the cursor where it is.
func (c *Cursor) EnterAcknowledgement(k int) {
	for i, row := range c.rows {
		if row.Ack == k && row.Kind == Code {
			c.at = i
			return
		}
	}
}

// Move steps the cursor by delta rows it can land on — past any note — clamped to
// the pane and, while a selection is alive, to the Excerpt that selection
// anchored in. A Comment anchors inside one Excerpt, so rather than let the
// selection grow somewhere it cannot be raised and reject it later, the movement
// itself is refused (#57). It reports whether the boundary blocked it, so the
// caller can say why nothing moved.
//
// The clamp is conditioned on a live selection rather than on the keypress, so a
// key that first clears the selection and then moves is unaffected by it.
func (c *Cursor) Move(delta int) (blocked bool) {
	if len(c.rows) == 0 {
		return false
	}
	direction, count := 1, delta
	if delta < 0 {
		direction, count = -1, -delta
	}
	target := c.at
	for ; count > 0; count-- {
		next := target + direction
		for next >= 0 && next < len(c.rows) && c.rows[next].Kind.PassedOver() {
			next += direction
		}
		if next < 0 || next >= len(c.rows) {
			break
		}
		target = next
	}
	if c.sel >= 0 && target != c.at {
		anchor := c.rows[c.sel]
		if c.rows[target].Kind != Code || !c.rows[target].SameExcerpt(anchor) {
			return true
		}
	}
	c.at = target
	return false
}

// Extend grows the selection by moving the cursor, dropping an anchor at the
// current row first if none is set. It backs shift+arrow, the editor-conventional
// way to select a range without first pressing a select key.
//
// A refused movement leaves no trace: the anchor it would have dropped is taken
// back, so a shift+arrow at an Excerpt boundary does not leave the Reviewer in a
// selection they never made and did not see begin.
func (c *Cursor) Extend(delta int) (blocked bool) {
	if len(c.rows) == 0 {
		return false
	}
	was := c.sel
	if c.sel < 0 {
		c.sel = c.at
	}
	if c.Move(delta) {
		c.sel = was
		return true
	}
	return false
}

// ToggleSelect drops the selection's anchor on the cursor's row, or takes it
// back if it is already there.
func (c *Cursor) ToggleSelect() {
	if c.sel == c.at {
		c.sel = -1
		return
	}
	c.sel = c.at
}

// Selecting reports whether a selection is alive: an anchor has been dropped.
func (c Cursor) Selecting() bool { return c.sel >= 0 }

// Anchor is the row the selection began at, while one is alive.
func (c Cursor) Anchor() (Row, bool) {
	if c.sel < 0 {
		return Row{}, false
	}
	return c.rows[c.sel], true
}

// ClearSelection takes back the selection's anchor, if any.
func (c *Cursor) ClearSelection() { c.sel = -1 }

// Selection returns the run currently selected, and whether it can be anchored.
// It may cross from the before-side to the after-side of a unified diff: the
// Reviewer reads one interleaved block, and a point is often about the removal
// and its replacement together (#57). It may not straddle two Excerpts — the
// clamp in Move keeps a live selection inside one, so this asserts rather than
// assumes it.
func (c Cursor) Selection() (Run, bool) {
	if len(c.rows) == 0 {
		return Run{}, false
	}
	start := c.at
	if c.sel >= 0 {
		start = c.sel
	}
	end := c.at
	if start > end {
		start, end = end, start
	}
	first, last := c.rows[start], c.rows[end]
	if first.Kind != Code || last.Kind != Code || !first.SameExcerpt(last) {
		return Run{}, false
	}
	run := Run{
		Ack:     first.Ack,
		Excerpt: first.Excerpt,
		Start:   RowRef{Side: first.Side, Line: first.Number},
		End:     RowRef{Side: last.Side, Line: last.Number},
		Rows:    end - start + 1,
	}
	if first.Block > 0 && last.Block > 0 && !(first.CodeLine && last.CodeLine) {
		// A run of blocks: the daemon takes each block whole, with whatever the
		// Anchor needs to read it by (a table's header row), and the rows of one
		// block need not be one run, so the ends name blocks, not a range of rows.
		// A run from or to a line of a code block takes that block whole too.
		counted := map[int]bool{}
		for _, row := range c.rows[start : end+1] {
			if row.Block > 0 && !counted[row.Block] {
				counted[row.Block] = true
				run.Blocks++
			}
		}
		run.Rows = last.Rows[len(last.Rows)-1] - first.Rows[0] + 1
	}
	return run, true
}

// InSelection reports whether row i is selected: within the selection while
// one is alive, or else the cursor's own row.
func (c Cursor) InSelection(i int) bool {
	if c.sel < 0 {
		return i == c.at
	}
	lo, hi := c.sel, c.at
	if lo > hi {
		lo, hi = hi, lo
	}
	return i >= lo && i <= hi
}
