package review

import (
	"fmt"
	"path/filepath"
	"strings"
)

// AnchorEndpoint names one row of a Step's rendering: the Side it belongs to and
// its line number on that side. Both are needed because a new-side Excerpt renders
// as a unified diff, where a before-side row and an after-side row can carry the
// same number. A (Side, Line) pair is unambiguous within a single Excerpt, since
// no two edits can claim the same removed line. An empty Side means the Excerpt's
// own side.
type AnchorEndpoint struct {
	Side Side
	Line int
}

// AnchorTarget names the run of rendered rows the Reviewer selected: which Excerpt
// it lies in, and the rows at each end of it. It is the two ends rather than the
// range itself because the run may cross from the before-side to the after-side,
// and dbn — not the client — is the authority on what order those rows are in.
//
// Acknowledgement, when set, says the run lies in acknowledged code the Reviewer
// expanded: ExcerptIndex then counts into that Acknowledgement's expansion rather
// than the Step's own Excerpts.
//
// Blocks, when set, says the Reviewer selected whole blocks of a Document
// rather than rows: each end then names a row of the block at that end, and the
// selection is every block from one to the other (#148).
//
// Step, when set, is the Step the run lies in, numbered from 1; unset, it is
// the Step in view. A window writing a Comment holds still while the review
// moves on in another window, so the Step it began on is not always the one
// in view by the time it saves (#200).
type AnchorTarget struct {
	Step            int
	Acknowledgement *int
	ExcerptIndex    int
	Start, End      AnchorEndpoint
	Blocks          bool
}

// AnchorSegment is one side-qualified run of lines within an Anchor. An Anchor
// selected out of a unified diff alternates between the sides, so its extent is a
// list of these rather than a single range; a one-sided Anchor is the list of one.
type AnchorSegment struct {
	Side      Side
	FirstLine int
	LastLine  int
}

// Anchor is dbn's composed reference to a selected run of rendered lines. It
// exists because the expensive part of raising a point during review is the
// pointing, not the saying: an Anchor carries the repository, file, lines, the
// Step it sits in, and the code itself, so pasting it into a chat needs no
// further explanation and it still makes sense after the agent's context has been
// compacted.
//
// Its extent may cross sides, because the Reviewer reads a unified diff and a
// point is often about the removal and its replacement together (#57).
type Anchor struct {
	Repository string
	File       string
	Segments   []AnchorSegment
	StepName   string
	Lines      []Line
	// HeadingPath is the heading path of the Anchor's first line, when it lies
	// in a Document: the headings that line sits under, outermost first. It
	// says which section a point is about, so neither the Round nor the
	// Reviewer has to; a selection that crosses into the next section quotes
	// that section's heading among its lines (#145).
	HeadingPath []string
	// AcknowledgementReason is set when the Anchor lies in acknowledged code: a
	// point raised there disputes the Acknowledgement's reason as well
	// as the line, so the Anchor carries the claim it disputes.
	AcknowledgementReason string
	// Acknowledgement is the index, within its Step, of the Acknowledgement the
	// Anchor lies in, or nil for the Step's own code — so a surface can tell which
	// Acknowledgement a Comment was raised in.
	Acknowledgement *int
	// ChangedOnDisk is set when the file had been edited since the round was
	// posted. The Anchor still quotes what the Reviewer saw — the posted version —
	// so its line numbers may no longer match the file, and the agent is told.
	ChangedOnDisk bool
	// PreviousRound is the round the Anchor's previous-side rows were read from,
	// when it quotes lines that round had and this one replaced or withdrew; 0
	// when it quotes none.
	PreviousRound int
}

// Anchor composes an Anchor for a selection within the Step in view, or the
// Step the target names. Its rows
// are taken from the Excerpt's own rendering, so an Anchor only ever quotes rows
// the Reviewer actually saw: the contiguous run between the two endpoints or,
// for a selection of blocks, those blocks' rows.
func (s *Session) Anchor(target AnchorTarget) (Anchor, error) {
	if s.current == nil {
		return Anchor{}, reject(RejectedNoRound, "there is no Round to anchor into")
	}
	n, err := s.anchoredStep(target)
	if err != nil {
		return Anchor{}, err
	}

	step := s.current.Steps[n-1]
	excerpt, in, reason, err := s.anchoredExcerpt(step, target)
	if err != nil {
		return Anchor{}, err
	}
	// The Excerpt's rendering is the authority on which rows exist and what order
	// they are in, so the selection is resolved against it rather than re-derived.
	view := s.resolveExcerpt(excerpt, in)
	if view.Problem != "" {
		return Anchor{}, fmt.Errorf("could not read the selected code: %s", view.Problem)
	}

	rows, err := s.selectedRows(view, target)
	if err != nil {
		return Anchor{}, err
	}

	var ackIndex *int
	if target.Acknowledgement != nil {
		index := *target.Acknowledgement
		ackIndex = &index
	}

	// A stand-in row is honest on screen but would be a fabrication in an Anchor,
	// which is quoted as source and acted on. An unreadable before-side means the
	// selection cannot be quoted at all; a signpost is only a reference to code
	// drawn in another Step, so it is dropped and the rest still quotes.
	//
	// A row quoted only for context is not what the Anchor points at, so it is
	// left out of the extent the Comment is marked and located by.
	var lines, pointed []Line
	var path []string
	for _, row := range rows {
		if row.line.Unreadable {
			return Anchor{}, fmt.Errorf("could not read the selected code: %s", row.line.Text)
		}
		if row.line.Content() {
			lines = append(lines, row.line)
			if !row.context {
				if len(pointed) == 0 {
					path = headingPathOf(view, row.line, target.Blocks)
				}
				pointed = append(pointed, row.line)
			}
		}
	}
	return Anchor{
		Repository: excerpt.Repository,
		File:       excerpt.File,
		Segments:   segmentsOf(pointed),
		StepName:   step.Name,
		Lines:      lines,

		HeadingPath:           path,
		AcknowledgementReason: reason,
		Acknowledgement:       ackIndex,
		ChangedOnDisk:         view.ChangedOnDisk,
		PreviousRound:         s.previousRoundIn(lines),
	}, nil
}

// anchoredStep is the number of the Step a target lies in: the one it names,
// or the Step in view.
func (s *Session) anchoredStep(target AnchorTarget) (int, error) {
	if target.Step == 0 {
		if s.stepInView() == 0 {
			return 0, reject(RejectedNoSuchStep, "you can only anchor within a Step, not the Overview or an intro")
		}
		return s.stepInView(), nil
	}
	if target.Step < 0 || target.Step > len(s.current.Steps) {
		return 0, reject(RejectedNoSuchStep,
			"there is no Step %d; this Round has %d", target.Step, len(s.current.Steps))
	}
	return target.Step, nil
}

// quotedRow is a row an Anchor quotes, and whether it is quoted only so the
// rows selected can be read: a table's header row, above a row of the table.
type quotedRow struct {
	line    Line
	context bool
}

// selectedRows is the rows of an Excerpt's rendering a selection takes, in the
// order they were rendered: the contiguous run between its two ends or, for a
// selection of blocks, every row of the blocks from one end's to the other's,
// with the header row of any table they are rows of.
func (s *Session) selectedRows(view ExcerptView, target AnchorTarget) ([]quotedRow, error) {
	start, err := rowIndex(view.Lines, target.Start, view.Excerpt)
	if err != nil {
		return nil, err
	}
	end, err := rowIndex(view.Lines, target.End, view.Excerpt)
	if err != nil {
		return nil, err
	}
	// The ends are rows, not bounds, so which was selected first carries no meaning.
	if start > end {
		start, end = end, start
	}
	if !target.Blocks {
		var rows []quotedRow
		for _, line := range view.Lines[start : end+1] {
			rows = append(rows, quotedRow{line: line})
		}
		return rows, nil
	}

	first, last := view.Lines[start].Block, view.Lines[end].Block
	if first == 0 || last == 0 {
		return nil, reject(RejectedBadSelection, "a selection of blocks must start and end in a block")
	}
	selected := func(b int) bool { return b >= first && b <= last }
	headers := map[int]bool{}
	for b := first; b <= last; b++ {
		if h := s.headerOf(view, b); h > 0 && !selected(h) {
			headers[h] = true
		}
	}
	// A block's rows are not always one run, so they are gathered by the block
	// they name rather than by position. The blank lines between the blocks are
	// kept, so the Anchor reads as the source does.
	lo, hi := -1, -1
	for i, line := range view.Lines {
		if selected(line.Block) {
			if lo < 0 {
				lo = i
			}
			hi = i
		}
	}
	var rows []quotedRow
	for i, line := range view.Lines {
		switch {
		case headers[line.Block]:
			rows = append(rows, quotedRow{line: line, context: true})
		case selected(line.Block), line.Block == 0 && i > lo && i < hi:
			rows = append(rows, quotedRow{line: line})
		}
	}
	return rows, nil
}

// headingPathOf is the heading path an Anchor names, read from the first row
// it points at as the Reviewer's surface heads that row: for a selection of
// blocks (the formatted view), the path of the block the row is in; for a
// selection of lines (the source view), the row's own, which for a line an edit
// replaced is the old Document's, and for a blank line that of the text above
// it. A row of code has none.
func headingPathOf(view ExcerptView, first Line, ofBlocks bool) []string {
	if ofBlocks && first.Block > 0 && first.Block <= len(view.Blocks) {
		return view.Blocks[first.Block-1].Path
	}
	return first.Path
}

// anchoredExcerpt finds the Excerpt a selection lies in — one of the Step's own,
// or one an Acknowledgement expands into — and, for the latter, the reason the
// Acknowledgement gave. The expansion is derived by the same helper that drew it,
// so what the Reviewer saw and what the Anchor resolves against cannot drift.
func (s *Session) anchoredExcerpt(step Step, target AnchorTarget) (Excerpt, drawnIn, string, error) {
	if target.Acknowledgement == nil {
		if target.ExcerptIndex < 0 || target.ExcerptIndex >= len(step.Excerpts) {
			return Excerpt{}, drawnIn{}, "", reject(RejectedBadSelection,
				"Step %d has no Excerpt %d", s.position, target.ExcerptIndex)
		}
		return step.Excerpts[target.ExcerptIndex],
			drawnIn{step: step, at: target.ExcerptIndex, all: s.current.Steps}, "", nil
	}

	ackIndex := *target.Acknowledgement
	if ackIndex < 0 || ackIndex >= len(step.Acknowledgements) {
		return Excerpt{}, drawnIn{}, "", reject(RejectedBadSelection,
			"Step %d has no Acknowledgement %d", s.position, ackIndex+1)
	}
	ack := step.Acknowledgements[ackIndex]
	parts := s.acknowledgedParts(ack)
	if target.ExcerptIndex < 0 || target.ExcerptIndex >= len(parts) {
		return Excerpt{}, drawnIn{}, "", reject(RejectedBadSelection,
			"Acknowledgement %d of Step %d has no Excerpt %d", ackIndex+1, s.position, target.ExcerptIndex)
	}
	part := parts[target.ExcerptIndex]
	if part.opaque != nil {
		return Excerpt{}, drawnIn{}, "", reject(RejectedBadSelection,
			"%s is an Opaque Change (%s) with no lines to select", part.opaque.File, part.opaque.Kind)
	}
	return part.excerpt, expansionContext(parts, target.ExcerptIndex), ack.Reason, nil
}

// rowIndex finds the endpoint among an Excerpt's rendered rows. An endpoint that
// names no row is a selection of something never on screen, which is a rejection
// rather than a silent nearest-match.
func rowIndex(lines []Line, endpoint AnchorEndpoint, excerpt Excerpt) (int, error) {
	side := endpoint.Side
	if side == "" {
		side = excerpt.Side
	}
	for i, line := range lines {
		// A signpost is a reference to a before-side drawn in another Step, not a
		// place in this one, so it is not somewhere a selection can start or end.
		// An unreadable row is skipped here only in the sense that it still
		// matches: it stands where real, accounted-for code is, and selecting it
		// earns the refusal below rather than a "no such line".
		if line.Signpost {
			continue
		}
		if line.Side == side && line.Number == endpoint.Line {
			return i, nil
		}
	}
	return 0, reject(RejectedBadSelection,
		"this Excerpt shows no %s-side line %d", side, endpoint.Line)
}

// previousRoundIn is the round any previous-side rows among lines came from.
func (s *Session) previousRoundIn(lines []Line) int {
	for _, line := range lines {
		if line.Side == PreviousSide {
			return s.previousNumber()
		}
	}
	return 0
}

// segmentsOf collapses a run of rendered lines into the side-qualified ranges it
// covers, in the order they were rendered.
func segmentsOf(lines []Line) []AnchorSegment {
	var out []AnchorSegment
	for _, line := range lines {
		if n := len(out); n > 0 && out[n-1].Side == line.Side && out[n-1].LastLine+1 == line.Number {
			out[n-1].LastLine = line.Number
			continue
		}
		out = append(out, AnchorSegment{Side: line.Side, FirstLine: line.Number, LastLine: line.Number})
	}
	return out
}

// Location says where the Anchor points, in the Reviewer's terms rather than
// dbn's: "src/fetch.ts — before 651 — after 691-697". It names both sides because
// a before-side number is a line that no longer exists on disk, and an agent
// handed only the numbers would otherwise edit the wrong place. The sides are
// held apart by a dash rather than a comma, because a comma already separates the
// several ranges one side can carry: "before 651, 700 — after 691-710". Lines
// quoted from the previous round a Revision Round is compared with get a group
// of their own, "round 2 14", since their numbers are positions in that round
// and in neither side of this one.
func (a Anchor) Location() string {
	return a.location(a.File)
}

// location is Location with the file named as given.
func (a Anchor) location(file string) string {
	parts := []string{file}
	for _, group := range []struct {
		side  Side
		label string
	}{{OldSide, "before"}, {PreviousSide, fmt.Sprintf("round %d", a.PreviousRound)}, {NewSide, "after"}} {
		if ranges := rangesOn(a.Segments, group.side); ranges != "" {
			parts = append(parts, group.label+" "+ranges)
		}
	}
	return strings.Join(parts, " — ")
}

// rangesOn lists one side's line ranges, merging runs that meet — the after-side
// of a selection arrives as several segments when before-side rows are injected
// between them, but it reads as the one range it is.
func rangesOn(segments []AnchorSegment, side Side) string {
	var merged []AnchorSegment
	for _, segment := range segments {
		if segment.Side != side {
			continue
		}
		if n := len(merged); n > 0 && merged[n-1].LastLine+1 >= segment.FirstLine {
			if segment.LastLine > merged[n-1].LastLine {
				merged[n-1].LastLine = segment.LastLine
			}
			continue
		}
		merged = append(merged, segment)
	}
	var out []string
	for _, segment := range merged {
		if segment.FirstLine == segment.LastLine {
			out = append(out, fmt.Sprintf("%d", segment.FirstLine))
			continue
		}
		out = append(out, fmt.Sprintf("%d-%d", segment.FirstLine, segment.LastLine))
	}
	return strings.Join(out, ", ")
}

// headingSeparator sets the file and each heading of a heading path apart in
// an Anchor's Re: line. It is the TUI's headingSeparator, which draws the
// Excerpt's file header the same way; no package both import could hold it
// once, so a change to one is a change to both.
const headingSeparator = " › "

// Render produces the paste-ready text. It leads with a line the agent can read
// at a glance and follows with the code, each line numbered and marked so a
// changed line is unambiguous even stripped of colour. The marker comes from the
// line's own side, since the run may cross from the before-side to the after-side.
func (a Anchor) Render() string {
	var b strings.Builder
	where := fmt.Sprintf("Step %q", a.StepName)
	if a.AcknowledgementReason != "" {
		where = fmt.Sprintf("acknowledged in Step %q (%s)", a.StepName, a.AcknowledgementReason)
	}
	// The heading path follows the file as it does in the Excerpt's header, so
	// the agent reads the place the way the Reviewer saw it.
	file := strings.Join(append([]string{a.File}, a.HeadingPath...), headingSeparator)
	fmt.Fprintf(&b, "Re: %s — %s in %s", a.location(file), where, filepath.Base(a.Repository))
	if a.ChangedOnDisk {
		b.WriteString(" (file changed since this round was posted; line numbers are from the posted version)")
	}
	if a.PreviousRound > 0 {
		fmt.Fprintf(&b, " (includes lines removed since round %d)", a.PreviousRound)
	}
	b.WriteString("\n\n")
	for _, line := range a.Lines {
		marker := " "
		switch {
		case line.Side == PreviousSide:
			// A line the previous round had, so its number is a position in that
			// round, not in either side of this one; the prefix says which.
			marker = fmt.Sprintf("- r%d", a.PreviousRound)
		case line.Changed && line.Side == OldSide:
			marker = "-"
		case line.Changed:
			marker = "+"
		}
		fmt.Fprintf(&b, "%s %5d | %s\n", marker, line.Number, strings.ReplaceAll(line.Text, "\t", "    "))
	}
	return b.String()
}
