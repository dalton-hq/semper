package api

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/dalton-hq/semper/internal/provider"
)

// rawRefusal is a refusal kept as the backend's own line: "the provider
// refused: <call>: HTTP <status>: <message>". Answers and sends kept it so
// before Semper put each refusal in words, and a refusal no rule names yet
// is still kept so. The input keeps it as it was (inputs are the source of
// truth); only what the person reads changes.
var rawRefusal = regexp.MustCompile(`^the provider refused: ([A-Z][A-Za-z0-9]*): HTTP ([1-5][0-9][0-9]): (.*)$`)

// refusalWords is a recorded refusal as the person reads it: in words, never
// "HTTP 404: Error", and claiming no cause Semper cannot know. A 404 kept
// without its Connect code may mean the request is gone or the call is not
// known (DECISIONS 286): Semper did not keep which, so it says both, and
// what to do (DECISIONS 294). Anything else is returned as it is.
func refusalWords(p provider.ID, s string) string {
	m := rawRefusal.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return s
	}
	name := providerName(p)
	status, _ := strconv.Atoi(m[2])
	if status == http.StatusNotFound {
		return name + " said it could not find this, so nothing changed. It may no longer have the request, or it may not know the call: Semper did not keep which. Check it in " + name + "."
	}
	if why := strings.TrimRight(strings.TrimSpace(m[3]), "."); why != "" && !saysNothing(why, status) {
		return fmt.Sprintf("%s did not accept this: %q. Nothing changed. Check it in %s.", name, why, name)
	}
	return name + " did not accept this, so nothing changed. Check it in " + name + "."
}

// saysNothing reports whether a backend's message adds nothing to its
// status: "Error", or the status's own text.
func saysNothing(msg string, status int) bool {
	return strings.EqualFold(msg, "error") || strings.EqualFold(msg, http.StatusText(status))
}
