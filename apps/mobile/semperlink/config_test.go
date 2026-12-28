package semperlink

import (
	"encoding/json"
	"os"
	"testing"
)

// TestThePhoneAppLogsNoPluginCall: Capacitor logs every plugin call and its
// result in a debug build, to logcat and the web view's console. Those carry
// the pairing link with its secret and the mirror's key, so the app turns
// that logging off for every build (DECISIONS 244).
func TestThePhoneAppLogsNoPluginCall(t *testing.T) {
	raw, err := os.ReadFile("../capacitor.config.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		LoggingBehavior string `json:"loggingBehavior"`
		Android         struct {
			LoggingBehavior *string `json:"loggingBehavior"`
		} `json:"android"`
		IOS struct {
			LoggingBehavior *string `json:"loggingBehavior"`
		} `json:"ios"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.LoggingBehavior != "none" {
		t.Errorf("loggingBehavior = %q, want none", cfg.LoggingBehavior)
	}
	if cfg.Android.LoggingBehavior != nil || cfg.IOS.LoggingBehavior != nil {
		t.Error("a platform overrides loggingBehavior; keep it in one place, set to none")
	}
}
