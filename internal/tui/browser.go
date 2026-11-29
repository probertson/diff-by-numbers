package tui

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os/exec"
	"runtime"
	"slices"

	"github.com/charmbracelet/x/ansi"
	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// The Browser App is a page the daemon serves for each review, a second
// window on it beside the TUI. The TUI only opens it and says where it is;
// the page follows the review, and acts on it, through dbn by itself.

// openInBrowser opens a URL in the Reviewer's default browser with the
// system's own opener. It returns once the opener has started, without waiting
// on the browser.
func openInBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	// Left unset, the opener's output goes nowhere rather than over the screen.
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// pageURL is where the page for the review this window has open is served, or
// false at the Inbox, where no review is open. Like every report to dbn about
// the page, it names the review the window's client is on.
func (m model) pageURL() (string, bool) {
	if m.client.review == "" {
		return "", false
	}
	return m.client.base + daemon.PagePath(m.client.review), true
}

// hyperlink makes text a terminal hyperlink to url (OSC 8). A terminal that
// does not know the sequence shows the text alone.
func hyperlink(url, text string) string {
	return ansi.SetHyperlink(url) + text + ansi.ResetHyperlink()
}

// openPage opens the review's page and says where it is, which is all a
// Reviewer whose terminal cannot open a browser needs. Without an opener, or
// when it fails, it only says where.
func (m model) openPage() model {
	url, ok := m.pageURL()
	if !ok {
		return m
	}
	link := hyperlink(url, url)
	if m.openURL == nil || m.openURL(url) != nil {
		m.pageNotice = "open " + link + " in your browser"
		return m
	}
	m.pageNotice = "opened " + link + " in your browser"
	return m
}

// screen is which of the screens the page tells apart this window shows for
// the review it has open: the Comment List, which every window shows, with a
// note being written from it; the Hand Off check, which every window shows
// too; the conclusion screen, or anything else reached from it, which dbn
// holds no stop for since it stays on the last Step; or any other, which the
// page draws from where dbn holds the Reviewer.
func (m model) screen() daemon.ScreenWire {
	switch {
	case m.mode == modeUnanswered:
		return daemon.ScreenWire{Screen: daemon.ScreenHandOffCheck}
	case m.mode == modeList || (m.mode == modeNote && m.noteReturn == modeList):
		list := daemon.ListWire{From: daemon.ScreenReview, At: m.commentCursor}
		if m.listReturn == modeConclusion {
			list.From = daemon.ScreenConclusion
		}
		if filter := m.commentFilter; filter.active {
			list.Only = &daemon.ListFilterWire{Repository: filter.repository, File: filter.file}
			for _, row := range filter.rows {
				list.Only.Rows = append(list.Only.Rows, daemon.ListedRowWire{Side: row.Side, Line: row.Line})
			}
		}
		return daemon.ScreenWire{Screen: daemon.ScreenList, List: &list}
	case m.pastTheLastStep():
		return daemon.ScreenWire{Screen: daemon.ScreenConclusion}
	}
	return daemon.ScreenWire{Screen: daemon.ScreenReview}
}

// sameScreen reports whether two windows' screens are the same.
func sameScreen(a, b daemon.ScreenWire) bool {
	if a.Screen != b.Screen || (a.List == nil) != (b.List == nil) {
		return false
	}
	if a.List == nil {
		return true
	}
	x, y := *a.List, *b.List
	if x.From != y.From || x.At != y.At || (x.Only == nil) != (y.Only == nil) {
		return false
	}
	return x.Only == nil || (x.Only.Repository == y.Only.Repository && x.Only.File == y.Only.File &&
		slices.Equal(x.Only.Rows, y.Only.Rows))
}

// reportScreenChange tells dbn what changed between the window as it was and
// as it is: a review set aside for the Inbox, a review opened, a move to or
// from the conclusion screen, onto, through or off the Comment List, or into
// or out of the Hand Off check. A poll that put the window on a screen every
// window shows or took it off one, following another window, says nothing,
// since dbn already holds what it followed. Nothing else is reported, since
// the page follows every other move from dbn itself.
func (m model) reportScreenChange(was model, polled bool) model {
	if m.screenReport == nil {
		return m
	}
	before, now := was.client.review, m.client.review
	if before == now {
		if now == "" || sameScreen(was.screen(), m.screen()) {
			return m
		}
		if polled && (followedScreen(was.screen()) || followedScreen(m.screen())) {
			return m
		}
		m.moves = max(m.moves, m.screenReport(now, m.screen()))
		return m
	}
	if before != "" {
		m.screenReport(before, daemon.ScreenWire{Screen: daemon.ScreenInbox})
	}
	if now != "" {
		m.moves = max(m.moves, m.screenReport(now, m.screen()))
	}
	return m
}

// reportScreen tells dbn which screen the window shows for a review, answering
// how many moves the review has had, as reportCursor does.
func (c client) reportScreen(reviewID string, screen daemon.ScreenWire) int {
	return c.on(reviewID).reportMove("/screen", screen)
}

// followedScreen reports whether a window follows another onto a screen: one
// every window shows.
func followedScreen(screen daemon.ScreenWire) bool {
	return slices.Contains([]daemon.Screen{daemon.ScreenList, daemon.ScreenConclusion, daemon.ScreenHandOffCheck}, screen.Screen)
}

// reportCursor tells dbn where the cursor is on a review, for the review's page
// and every other window to follow, answering how many moves the review has
// had (daemon.MovesWire). Like an intent, a failure is left for the next poll
// to surface, and answers none.
func (c client) reportCursor(reviewID string, at daemon.ReviewCursorWire) int {
	return c.on(reviewID).reportMove("/cursor", at)
}

// reportReading tells dbn the reading aids the window shows on a review, for
// every other window to follow, answering as reportCursor does.
func (c client) reportReading(reviewID string, reading daemon.ReadingWire) int {
	return c.on(reviewID).reportMove("/reading", reading)
}

// reportDraft tells dbn the window opened a note on a review or closed it.
// Like an intent, a failure is left for the next poll to surface.
func (c client) reportDraft(reviewID string, report daemon.DraftReportWire) {
	c.on(reviewID).report("/draft", report)
}

// newWindowID is an id for this window among those open on a review.
func newWindowID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "tui-" + hex.EncodeToString(b)
}

// drafting is the review this window has a note open on, if any.
func (m model) drafting() (string, bool) {
	return m.client.review, m.mode == modeNote && m.client.review != ""
}

// reportDraftChange tells dbn of a note the window opened or closed between
// the window as it was and as it is.
func (m model) reportDraftChange(was model) {
	if m.draftReport == nil {
		return
	}
	before, wasDrafting := was.drafting()
	now, drafting := m.drafting()
	if before == now && wasDrafting == drafting {
		return
	}
	if wasDrafting {
		m.draftReport(before, daemon.DraftReportWire{Window: m.window})
	}
	if drafting {
		m.draftReport(now, daemon.DraftReportWire{Window: m.window, Open: true})
	}
}

// reportDraftStillOpen tells dbn again of the note the window has open, with
// each poll: dbn lets go of a draft no longer reported, since a window killed
// with a note open never says it closed.
func (m model) reportDraftStillOpen() {
	if review, drafting := m.drafting(); drafting && m.draftReport != nil {
		m.draftReport(review, daemon.DraftReportWire{Window: m.window, Open: true})
	}
}

// reportDraftClosed tells dbn the window's note is gone, as the window
// closes.
func (m model) reportDraftClosed() {
	if review, drafting := m.drafting(); drafting && m.draftReport != nil {
		m.draftReport(review, daemon.DraftReportWire{Window: m.window})
	}
}

// report posts a report about the page to dbn, fire and forget.
func (c client) report(path string, report any) {
	body, _ := json.Marshal(report)
	response, err := http.Post(c.url(path), "application/json", bytes.NewReader(body))
	if err != nil {
		return
	}
	response.Body.Close()
}

// reportMove posts a report of the review's cursor or reading aids, and reads
// how many moves the review has had, or 0 when dbn did not say.
func (c client) reportMove(path string, report any) int {
	body, _ := json.Marshal(report)
	response, err := http.Post(c.url(path), "application/json", bytes.NewReader(body))
	if err != nil {
		return 0
	}
	defer response.Body.Close()
	var moves daemon.MovesWire
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&moves) != nil {
		return 0
	}
	return moves.Moves
}

// pageLine is the Overview's line naming the page: its URL as text a terminal
// can pick up or the Reviewer can copy, and a link where the terminal allows.
func (m model) pageLine() string {
	url, ok := m.pageURL()
	if !ok {
		return ""
	}
	return labelSt.Render("In your browser") + "\n  " + hyperlink(url, url) + dimSt.Render("  (p opens it)") + "\n\n"
}
