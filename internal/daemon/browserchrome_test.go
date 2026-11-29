package daemon_test

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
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
		// would stop the browser with it.
		chrome.ctx, chrome.err = browser, chromedp.Do(browser)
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
	return ctx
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
	if _, err := chromedp.Run(ctx, chromedp.Poll[bool](expression, chromedp.WithPollingTimeout(5*time.Second))); err != nil {
		t.Fatalf("in Chrome, waiting for %s: %v", expression, err)
	}
}
