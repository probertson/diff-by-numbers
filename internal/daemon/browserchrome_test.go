package daemon_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// What only a browser can show is tested in a real Chrome, driven from Go
// (chromedp): which keys the page takes from the browser, what a click does,
// and the page following the change stream. The package shares one browser,
// started by the first test that needs it, each test in a tab of its own.

// chrome is the package's browser, once started.
var chrome struct {
	once   sync.Once
	ctx    context.Context
	err    error
	cancel context.CancelFunc
}

func TestMain(m *testing.M) {
	code := m.Run()
	if chrome.cancel != nil {
		chrome.cancel()
	}
	os.Exit(code)
}

// inChrome opens a tab in the package's browser for a test, closed when the
// test ends. Where no Chrome can be started the test is skipped, except in CI,
// where a browser test that cannot run fails rather than passing unseen.
func inChrome(t *testing.T) context.Context {
	t.Helper()
	chrome.once.Do(func() {
		allocator, cancelAllocator := chromedp.NewExecAllocator(context.Background(), chromedp.DefaultExecAllocatorOptions[:]...)
		browser, cancelBrowser := chromedp.NewContext(allocator)
		chrome.cancel = func() {
			cancelBrowser()
			cancelAllocator()
		}
		// The first action starts the browser; it takes no timeout, which
		// would stop the browser with it. It loads a blank page too, so the
		// first test does not pay for the browser's cold start in its budget.
		chrome.ctx, chrome.err = browser, chromedp.Do(browser, chromedp.Navigate("about:blank"))
	})
	if chrome.err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("could not start Chrome for the page's browser tests: %v", chrome.err)
		}
		t.Skipf("no Chrome to run the page in: %v", chrome.err)
	}
	tab, closeTab := chromedp.NewContext(chrome.ctx)
	t.Cleanup(closeTab)
	ctx, cancel := context.WithTimeout(tab, 30*time.Second)
	t.Cleanup(cancel)
	// Every tab is the same size, whatever the browser's window, so what
	// scrolls and what fits does not depend on the machine.
	do(t, ctx, chromedp.EmulateViewport(1200, 800))
	return ctx
}

// budget is how long a browser test waits for what it expects before failing:
// long enough for a loaded machine running the race detector.
const budget = 15 * time.Second

// pageServer is a test daemon for a page in Chrome to load. Its cleanup drops
// every connection still open before closing, so a change stream a page still
// holds cannot stall it.
func pageServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(daemon.New().Handler())
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	return server
}

// stopsFetched is how many times the page in a tab has fetched its stop, as
// a script in it counts them: each redraw fetches it once.
const stopsFetched = `performance.getEntriesByType("resource").filter(function (e) {
	return e.name.indexOf("/page/stop") >= 0;
}).length`

// settle waits until dbn has answered every action the page in a tab has
// sent: it presses w behind them, which changes nothing dbn holds, and waits
// for the page to switch its wrapping on dbn's answer, which comes only after
// every earlier action's.
func settle(t *testing.T, ctx context.Context) {
	t.Helper()
	was := eval[bool](t, ctx, `document.body.classList.contains("wrap-lines")`)
	do(t, ctx, chromedp.KeyEvent("w"))
	waitFor(t, ctx, fmt.Sprintf(`document.body.classList.contains("wrap-lines") === %t`, !was))
}

// do runs actions in a tab, failing the test on the first that fails.
func do(t *testing.T, ctx context.Context, actions ...chromedp.Action[chromedp.Void]) {
	t.Helper()
	if err := chromedp.Do(ctx, actions...); err != nil {
		t.Fatalf("in Chrome: %v", err)
	}
}

// eval is what a JavaScript expression comes to in a tab.
func eval[T any](t *testing.T, ctx context.Context, expression string) T {
	t.Helper()
	value, err := chromedp.Run(ctx, chromedp.Evaluate[T](expression))
	if err != nil {
		t.Fatalf("in Chrome, %s: %v", expression, err)
	}
	return value
}

// waitFor waits until a JavaScript expression holds in a tab.
func waitFor(t *testing.T, ctx context.Context, expression string) {
	t.Helper()
	if _, err := chromedp.Run(ctx, chromedp.Poll[bool](expression, chromedp.WithPollingTimeout(budget))); err != nil {
		t.Fatalf("in Chrome, waiting for %s: %v", expression, err)
	}
}
