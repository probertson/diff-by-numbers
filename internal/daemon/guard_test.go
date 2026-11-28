package daemon_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/probertson/diff-by-numbers/internal/daemon"
)

// wildcard is a path segment a route pattern leaves to the request.
var wildcard = regexp.MustCompile(`\{[a-z]+(?:\.\.\.)?\}`)

// changingRequest is a request to the route a pattern names, on the review
// reviewID, with every other wildcard given a number. A pattern that names no
// method answers every method, so it is posted to.
func changingRequest(t *testing.T, baseURL, pattern, reviewID string) *http.Request {
	t.Helper()
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		method, path = http.MethodPost, pattern
	}
	path = strings.ReplaceAll(path, "{review}", reviewID)
	path = wildcard.ReplaceAllString(path, "1")
	request, err := http.NewRequest(method, baseURL+path, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("build %s: %v", pattern, err)
	}
	request.Header.Set("Content-Type", "application/json")
	return request
}

// statusOf is the status the daemon answers a request with.
func statusOf(t *testing.T, request *http.Request) int {
	t.Helper()
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", request.Method, request.URL.Path, err)
	}
	defer response.Body.Close()
	return response.StatusCode
}

// guarded is a daemon serving one review, with the routes that change a
// review listed.
func guarded(t *testing.T) (server *httptest.Server, reviewID string, routes []string) {
	t.Helper()
	d := daemon.New()
	server = httptest.NewServer(d.Handler())
	t.Cleanup(server.Close)
	root := featureRepo(t)
	posted := postRound(t, server.URL, roundWithRepository(root, map[string]any{"root": root, "base": "main"}))
	routes = d.ChangingRoutes()
	if len(routes) == 0 {
		t.Fatal("expected the daemon to list the routes that change a review")
	}
	return server, posted.ReviewID, routes
}

func TestACrossSiteRequestCannotChangeAReview(t *testing.T) {
	server, reviewID, routes := guarded(t)

	for _, pattern := range routes {
		request := changingRequest(t, server.URL, pattern, reviewID)
		request.Header.Set("Sec-Fetch-Site", "cross-site")

		status := statusOf(t, request)

		if status != http.StatusForbidden {
			t.Errorf("%s: expected a cross-site request refused, got %d", pattern, status)
		}
	}
}

func TestARequestFromAnotherOriginCannotChangeAReview(t *testing.T) {
	server, reviewID, routes := guarded(t)

	for _, pattern := range routes {
		request := changingRequest(t, server.URL, pattern, reviewID)
		request.Header.Set("Origin", "http://elsewhere.example")

		status := statusOf(t, request)

		if status != http.StatusForbidden {
			t.Errorf("%s: expected a request from another origin refused, got %d", pattern, status)
		}
	}
}

func TestARequestToAnotherHostCannotChangeAReview(t *testing.T) {
	server, reviewID, routes := guarded(t)
	_, port, _ := strings.Cut(strings.TrimPrefix(server.URL, "http://"), ":")

	for _, pattern := range routes {
		request := changingRequest(t, server.URL, pattern, reviewID)
		request.Host = "rebound.example:" + port

		status := statusOf(t, request)

		if status != http.StatusForbidden {
			t.Errorf("%s: expected a request to another host refused, got %d", pattern, status)
		}
	}
}

func TestARequestAsTheTUISendsItIsLetThrough(t *testing.T) {
	server, reviewID, routes := guarded(t)

	for _, pattern := range routes {
		request := changingRequest(t, server.URL, pattern, reviewID)

		status := statusOf(t, request)

		if status == http.StatusForbidden {
			t.Errorf("%s: expected a request without a browser's headers let through, got %d", pattern, status)
		}
	}
}

func TestARouteThatOnlyReadsStillAnswersACrossSiteRequest(t *testing.T) {
	server, reviewID, _ := guarded(t)
	request, err := http.NewRequest(http.MethodGet, reviewURL(server.URL, reviewID)+"/view", nil)
	if err != nil {
		t.Fatalf("build GET /view: %v", err)
	}
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	request.Header.Set("Origin", "http://elsewhere.example")

	status := statusOf(t, request)

	if status != http.StatusOK {
		t.Errorf("expected GET /view answered as before, got %d", status)
	}
}
