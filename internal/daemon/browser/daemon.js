// How the page reaches dbn, and all it asks of it: take an action, give the
// stop the Reviewer is at, and say when either may have changed. The page's
// script reaches dbn through these three alone, so a page that reached dbn
// some other way would need only another version of this.
var daemon = (function () {
  var body = document.body;
  // The id dbn gave the page, which it names itself by, so that dbn knows
  // what its composer holds and when it closes.
  var page = encodeURIComponent(body.getAttribute("data-page"));

  // act asks dbn to take an action from the shared list, named by its ID and
  // the key that named it, with the text the composer sends in saving or
  // deleting, or the place the hover button comments on, and gives what dbn answered: what to
  // tell the Reviewer, any text to copy, and whether the composer is open.
  // An action dbn refuses because it closed the page's composer fails with
  // an error marked gone.
  function act(action, key, text, place) {
    return fetch(body.getAttribute("data-action-url"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ action: action, key: key, page: body.getAttribute("data-page"), text: text, place: place }),
      cache: "no-store",
    }).then(function (response) {
      if (!response.ok) {
        return response.text().then(function (text) {
          var error = new Error(text.trim() || "dbn answered " + response.status + ".");
          error.gone = response.status === 410;
          throw error;
        });
      }
      return response.json();
    });
  }

  // stop gives the HTML of the stop the Reviewer is at, its keybar naming w
  // by whether the page wraps its code lines, which is the page's own.
  function stop(wrapping) {
    var url = body.getAttribute("data-stop-url") + "?page=" + page + (wrapping ? "&wrap=on" : "");
    return fetch(url, { cache: "no-store" }).then(function (response) {
      if (response.status === 404) {
        throw new Error("dbn is no longer holding this review.");
      }
      if (!response.ok) {
        throw new Error("dbn answered " + response.status + ".");
      }
      return response.text();
    });
  }

  // follow calls on.redraw when the stop may have changed, on.cursor with
  // where the review's cursor moved to, on.open each time the page reaches
  // dbn, which may have missed changes, and on.lost when it loses dbn.
  function follow(on) {
    var events = new EventSource(body.getAttribute("data-events-url") + "?page=" + page);
    events.addEventListener("redraw", on.redraw);
    events.addEventListener("cursor", function (event) {
      on.cursor(JSON.parse(event.data));
    });
    events.addEventListener("open", on.open);
    events.addEventListener("error", on.lost);
  }

  return { act: act, stop: stop, follow: follow };
})();
