package events

import (
	"strings"
	"testing"
)

// The Standard Webhooks spec's own vector, from its Go library's
// webhook_test.go (TestWebhookSign).
func TestSignMatchesTheStandardWebhooksVector(t *testing.T) {
	got, err := Sign("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", "msg_p5jXN8AQM9LWM0D4loKWxJek", 1614265330, []byte(`{"test": 2432232314}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="; got != want {
		t.Fatalf("signature %s, want %s", got, want)
	}
}

func TestParseSecret(t *testing.T) {
	cases := map[string]string{
		"whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw": "",
		"MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw":       "whsec_",
		"whsec_!!!":                              "base64",
		"whsec_AAAA":                             "24 to 64",
		"whsec_" + strings.Repeat("A", 100):      "24 to 64",
	}
	for in, want := range cases {
		_, err := ParseSecret(in)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
}
