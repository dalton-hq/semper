package api

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/provider"
)

// TestProviderStatusSaysWhetherAReplyIsLinked: the composer links a reply to
// the message where the provider can, and quotes the message where it cannot
// (DECISIONS 193).
func TestProviderStatusSaysWhetherAReplyIsLinked(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replies bool
	}{
		{"links replies", true},
		{"quotes instead", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
				o.Capabilities = func(provider.ID) provider.Capabilities { return provider.Capabilities{Send: true, Replies: tc.replies} }
			})
			res, err := e.client.GetProviderStatus(context.Background(), connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Msg.Providers) == 0 {
				t.Fatal("no providers")
			}
			if got := res.Msg.Providers[0].Replies; got != tc.replies {
				t.Errorf("replies = %v, want %v", got, tc.replies)
			}
		})
	}
}
