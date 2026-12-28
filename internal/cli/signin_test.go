package cli

import (
	"context"
	"net/http"
	"regexp"
	"testing"

	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/daemon"
)

// signedInClient signs in through the socket, as semper open does, and
// returns an API client with the session.
func signedInClient(t *testing.T, base, sock string) semperv1connect.SemperServiceClient {
	t.Helper()
	link, err := daemon.RequestSignIn(context.Background(), sock)
	if err != nil {
		t.Fatal(err)
	}
	me, err := api.OpenPage(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	return semperv1connect.NewSemperServiceClient(&http.Client{Transport: me}, base)
}

var runningAt = regexp.MustCompile(`Semper is running at (http://127\.0\.0\.1:\d+)`)
