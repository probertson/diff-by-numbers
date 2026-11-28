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

// guard refuses a request that could change something unless it is the
// Reviewer's own: one sent from another website (the cross-origin check /mcp
// has always had), or to an address other than the daemon's, which is what a
// page reaching dbn through a rebound domain sends. A TUI sends neither a
// browser's headers nor a Host but the daemon's, so it is let through; so is
// every GET, which only reads. It sits in front of every route, so a route
// added later is guarded as soon as it is reached by anything but a GET.
func guard(next http.Handler) http.Handler {
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if changes(r.Method) && !toOwnAddress(r) {
			http.Error(w, "dbn takes changes only at its own address", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// toOwnAddress reports whether a request names the daemon in its Host: a
// loopback address, or localhost, at the port it arrived on.
func toOwnAddress(r *http.Request) bool {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return false
	}
	_, port, err := net.SplitHostPort(local.String())
	if err != nil {
		return false
	}
	host, hostPort, err := net.SplitHostPort(r.Host)
	if err != nil || hostPort != port {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// changes reports whether a request by method may change something. A route
// that changes a Review is never reached by a GET, so a GET is left to answer
// as it always has.
func changes(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}
