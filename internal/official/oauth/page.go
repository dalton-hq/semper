package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
)

// pageData is what the authorize page shows. Every value is text: the
// template escapes it.
type pageData struct {
	Platform string
	Client   string
	Host     string
	Local    bool
	Problem  string
	// While a request waits (DECISIONS 283): its match word, where the page
	// asks for its state and where it goes on, and the line for each end.
	Match    string
	Status   string
	Continue string
	Ended    ended
}

// ended is the one line the page shows when its request ends, with what to
// do next.
type ended struct{ Denied, Expired, Replaced string }

func endedWords(client string) ended {
	in := "the app you are connecting"
	if client != "" {
		in = client
	}
	return ended{
		Denied:   "Semper did not allow this. To connect, add Semper again in " + in + " and allow it in Semper.",
		Expired:  "This request expired after 10 minutes. Add Semper again in " + in + ", then allow it in Semper.",
		Replaced: "Another request took this one's place. Use the newest Semper page, or add Semper again in " + in + ".",
	}
}

// pageScript asks for the request's state every 2 seconds. It goes on once
// the person allowed it, and says so in one line when the request ended. It
// is the page's only script, allowed by its hash; the page works without it
// too, by looking again every 3 seconds. The poll sends no cookie, so behind
// ngrok's free plan it carries ngrok's header that skips its warning page,
// which would otherwise answer every poll (DECISIONS 302). Any other door
// ignores the header.
const pageScript = `(function () {
  var el = document.getElementById("wait");
  if (!el) return;
  var at = function (k) { return el.getAttribute("data-" + k); };
  var look = function () {
    fetch(at("status"), { cache: "no-store", credentials: "omit", headers: { "ngrok-skip-browser-warning": "1" } })
      .then(function (r) { if (r.status === 429) { throw new Error("slow down"); } return r.json(); })
      .then(function (j) {
        if (j.state === "allowed") { location.replace(at("continue")); return; }
        if (j.state === "waiting") { setTimeout(look, 2000); return; }
        el.textContent = at(j.state) || at("expired");
        el.className = "problem";
        el.setAttribute("role", "alert");
      }, function () { setTimeout(look, 5000); });
  };
  setTimeout(look, 2000);
})();`

var pagePolicy = func() string {
	sum := sha256.Sum256([]byte(pageScript))
	return "default-src 'none'; style-src 'unsafe-inline'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
		"'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
}()

// The page is the only HTML the door serves: no outside resources, one
// script allowed by its hash, and it cannot be framed.
var pageTmpl = template.Must(template.New("authorize").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
{{if .Continue}}<noscript><meta http-equiv="refresh" content="3;url={{.Continue}}"></noscript>
{{end}}<title>Connect to Semper</title>
<style>
/* Values from web/src/theme/tokens.css: no new colors. */
body { font: 16px/1.5 -apple-system, "Segoe UI", system-ui, sans-serif; margin: 0; background: #fcfcfd; color: #1c2024; }
main { max-width: 28rem; margin: 10vh auto; padding: 0 1.25rem; }
h1 { font-size: 1.375rem; font-weight: 600; margin: 0 0 1rem; }
p { margin: 0 0 1rem; }
.lead { font-weight: 600; }
.match { font-size: 1.25rem; }
.problem { color: #be292f; }
.quiet { color: #60646c; font-size: 0.875rem; }
@media (prefers-color-scheme: dark) {
  body { background: #18191b; color: #edeef0; }
  .problem { color: #ff9592; }
  .quiet { color: #94989f; }
}
</style>
</head>
<body>
<main>
<h1>Connect to Semper</h1>
{{if .Match}}
<p><strong>{{.Client}}</strong> wants to connect to Semper as {{.Platform}}. It sends you back to <strong>{{.Host}}</strong>{{if .Local}}, a program on the computer you opened this page on{{end}}.</p>
<p class="lead">In Semper on your computer, pick this word, then click Allow:</p>
<p><strong class="match">{{.Match}}</strong></p>
<p id="wait" class="quiet" role="status" data-status="{{.Status}}" data-continue="{{.Continue}}" data-denied="{{.Ended.Denied}}" data-expired="{{.Ended.Expired}}" data-replaced="{{.Ended.Replaced}}">Waiting for you in Semper. This page goes on by itself once you allow it.</p>
<p class="quiet">If you did not start this, close this page. Nothing connects unless you allow it in Semper.</p>
<script>` + pageScript + `</script>
{{else}}
<p class="problem" role="alert">{{.Problem}}</p>
{{end}}
</main>
</body>
</html>
`))

// page writes the authorize page with headers that keep it to itself.
func (s *Server) page(w http.ResponseWriter, status int, d pageData) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", pagePolicy)
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	if err := pageTmpl.Execute(w, d); err != nil {
		s.opt.Logger.Warn("could not write the authorize page", "err", err)
	}
}
