package daemon_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"

	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// Inline code is drawn in the page's yellow, as the TUI draws it, in each
// color scheme.
const (
	codeYellowLight = "rgb(122, 95, 0)"
	codeYellowDark  = "rgb(230, 195, 92)"
)

// onAReviewInChrome opens in Chrome the page of a review a post makes on a
// test daemon.
func onAReviewInChrome(t *testing.T, post func(baseURL string) string) (server *httptest.Server, reviewID string, ctx context.Context) {
	t.Helper()
	server = pageServer(t)
	// After the server, so that the tab closes first: the server waits on the
	// change stream the page holds open.
	ctx = inChrome(t)
	reviewID = post(server.URL)
	do(t, ctx, chromedp.Navigate(server.URL+daemon.PagePath(reviewID)))
	waitFor(t, ctx, `document.querySelector(".stop[data-keys]") !== null`)
	return server, reviewID, ctx
}

// inColorScheme has a tab draw its page as the system's light or dark color
// scheme asks.
func inColorScheme(t *testing.T, ctx context.Context, scheme string) {
	t.Helper()
	media := emulation.SetEmulatedMediaParams{
		Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}},
	}
	do(t, ctx, func(ctx context.Context, target *chromedp.Target) (chromedp.Void, error) {
		_, err := cdp.Call(ctx, target, emulation.SetEmulatedMedia, media)
		return chromedp.Void{}, err
	})
}

// colorOf is the color the element a selector finds is drawn in.
func colorOf(t *testing.T, ctx context.Context, selector string) string {
	t.Helper()
	return eval[string](t, ctx, `getComputedStyle(document.querySelector('`+selector+`')).color`)
}

// expectYellowInEachScheme checks that the element a selector finds is drawn
// in the page's yellow, in the light color scheme and in the dark.
func expectYellowInEachScheme(t *testing.T, ctx context.Context, selector string) {
	t.Helper()
	for _, scheme := range []struct{ name, yellow string }{
		{"light", codeYellowLight}, {"dark", codeYellowDark},
	} {
		inColorScheme(t, ctx, scheme.name)
		if got := colorOf(t, ctx, selector); got != scheme.yellow {
			t.Errorf("expected %s drawn %s in the %s scheme, got %s", selector, scheme.yellow, scheme.name, got)
		}
	}
}

func TestInlineCodeInAStepsExplanationIsYellow(t *testing.T) {
	_, _, ctx := onAReviewInChrome(t, func(baseURL string) string {
		return onAStepExplained(t, baseURL, "Retries now use `backoff()`.", "Fine?")
	})

	expectYellowInEachScheme(t, ctx, `.explanation code`)
}

func TestInlineCodeInAnAgentQuestionIsYellow(t *testing.T) {
	_, _, ctx := onAReviewInChrome(t, func(baseURL string) string {
		return onAStepExplained(t, baseURL, "all of it", "Should `backoff()` be capped?")
	})

	expectYellowInEachScheme(t, ctx, `.question-text code`)
}

func TestInlineCodeInAChaptersIntroIsYellow(t *testing.T) {
	_, _, ctx := onAReviewInChrome(t, func(baseURL string) string {
		round := chapteredRound(featureRepo(t))
		round["chapters"].([]any)[0].(map[string]any)["intro"] = "Covers `backoff()`."
		posted := postRound(t, baseURL, round)
		httpPost(t, reviewURL(baseURL, posted.ReviewID)+"/chapter/1")
		return posted.ReviewID
	})

	expectYellowInEachScheme(t, ctx, `.explanation code`)
}

func TestACodeBlockInAStepsExplanationKeepsTheProsesColor(t *testing.T) {
	_, _, ctx := onAReviewInChrome(t, func(baseURL string) string {
		return onAStepExplained(t, baseURL, "Retries now:\n\n```\nbackoff()\n```", "Fine?")
	})

	if code, prose := colorOf(t, ctx, `.explanation pre code`), colorOf(t, ctx, `.explanation`); code != prose {
		t.Errorf("expected the code block drawn %s as the prose is, got %s", prose, code)
	}
}

func TestInlineCodeInADocumentIsYellow(t *testing.T) {
	_, _, ctx := onANewDocumentInChrome(t, "# Retry policy\n\nRetries use `backoff()`.\n")

	expectYellowInEachScheme(t, ctx, `.document [data-place="1.0.b2"] code`)
}

func TestACodeBlockInADocumentKeepsTheProsesColor(t *testing.T) {
	_, _, ctx := onANewDocumentInChrome(t, "# Retry policy\n\n```\nbackoff()\n```\n")

	if code, prose := colorOf(t, ctx, `.document pre code`), colorOf(t, ctx, `.document`); code != prose {
		t.Errorf("expected the code block drawn %s as the prose is, got %s", prose, code)
	}
}

func TestInlineCodeOutsideTheCursorsBlockIsDimmed(t *testing.T) {
	server, reviewID, ctx := onANewDocumentInChrome(t, "# Retry policy\n\nRetries use `backoff()`.\n")

	reportCursor(t, server.URL, reviewID, daemon.CursorWire{Step: 1, Excerpt: 0, Block: 1})

	// What the code is drawn at, through every element it is drawn in.
	waitFor(t, ctx, `(function () {
		var opacity = 1;
		for (var at = document.querySelector('.document [data-place="1.0.b2"] code'); at !== null; at = at.parentElement) {
			opacity *= Number(getComputedStyle(at).opacity);
		}
		return opacity < 0.5;
	})()`)
}

func TestInlineCodeInAnEditedBlockIsYellowAndAnEditsWordsKeepTheirColor(t *testing.T) {
	_, _, ctx := onAReviewInChrome(t, func(baseURL string) string {
		return onAnEditedDocument(t, baseURL,
			"# Retry policy\n\nCall `retry now` when it fails.\n",
			"# Retry policy\n\nCall `retry later` when it fails.\n",
			lines{"new", 3, 3})
	})

	expectYellowInEachScheme(t, ctx, `.tracked span.code:not(:is(del, ins) *)`)
	for _, edit := range []string{"del", "ins"} {
		if code, change := colorOf(t, ctx, `.tracked `+edit+` span.code`), colorOf(t, ctx, `.tracked `+edit); code != change {
			t.Errorf("expected inline code in <%s> drawn %s as the change is, got %s", edit, change, code)
		}
	}
}
