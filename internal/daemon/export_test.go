package daemon

import "github.com/probertson/diff-by-numbers/internal/present"

// ChangingRoutes lists the patterns of the daemon's routes that change
// something, so a test can walk every one of them.
func (d *Daemon) ChangingRoutes() []string { return d.routes().changing() }

// PageOffers reports whether the page offers an action, and PageHandles
// whether dbn has a handler to take it with.
func PageOffers(id present.ActionID) bool { return pageOffers(id) }

func PageHandles(id present.ActionID) bool {
	_, ok := pageHandlers[id]
	return ok
}
