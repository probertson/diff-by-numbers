package daemon

import (
	"net"
	"net/http"
	"strings"
)

// routes is the daemon's mux, keeping the pattern of every route it is given so
// the ones that change something can be listed.
type routes struct {
	*http.ServeMux
	patterns []string
}

func newRoutes() *routes { return &routes{ServeMux: http.NewServeMux()} }

func (r *routes) Handle(pattern string, handler http.Handler) {
	r.patterns = append(r.patterns, pattern)
	r.ServeMux.Handle(pattern, handler)
}

func (r *routes) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	r.patterns = append(r.patterns, pattern)
	r.ServeMux.HandleFunc(pattern, handler)
}

// changing lists the patterns of the routes that change something: every one
// not reached by a GET. A pattern naming no method answers a POST too.
func (r *routes) changing() []string {
	var changing []string
	for _, pattern := range r.patterns {
		method, _, ok := strings.Cut(pattern, " ")
		if !ok || changes(method) {
			changing = append(changing, pattern)
		}
	}
	return changing
}

// guard refuses a request to a host other than the loopback, which is what a
// page reaching dbn through a rebound domain sends, whether it would change
// something or only read what dbn holds; and a request that could change
// something sent from another website (the cross-origin check /mcp has always
// had). A TUI sends neither a browser's headers nor a Host but the loopback's,
// so it is let through; so is every GET to the loopback, which only reads. It
// sits in front of every route, so a route added later is guarded as soon as
// it is reached. Each refusal says why in one line, which the page shows in
// its status line.
func guard(next http.Handler) http.Handler {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(refuse))
	return protection.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case toLoopback(r):
			next.ServeHTTP(w, r)
		case changes(r.Method):
			refuse(w, r)
		default:
			http.Error(w, "dbn answers only at localhost", http.StatusForbidden)
		}
	}))
}

// refuse answers a request that could change something which guard refuses.
func refuse(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "dbn takes changes only from its own page", http.StatusForbidden)
}

// toLoopback reports whether a request names the loopback in its Host:
// localhost or a loopback address, at whatever port, since a port forwarded
// to dbn's reaches it at another.
func toLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// changes reports whether a request by method may change something. A route
// that changes a Review is never reached by a GET, so a GET to the loopback
// is left to answer as it always has.
func changes(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}
