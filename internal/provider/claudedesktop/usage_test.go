package claudedesktop

import (
	"github.com/dalton-hq/semper/internal/poller"
	"strings"
	"testing"
)

func TestUsageReadsOnlyLocalFiles(t *testing.T) {
	tool := Usage("darwin", poller.UsageCadence())
	if err := tool.Check(); err != nil {
		t.Fatal(err)
	}
	if len(tool.Hosts) != 0 || len(tool.Writes) != 0 || len(tool.Keychain) != 0 {
		t.Errorf("Claude Desktop's local tasks have no host, write or key: %+v", tool)
	}
	for _, r := range tool.Reads {
		if !r.Uncounted {
			t.Errorf("%s is not marked as uncounted", r.Key)
		}
	}
	for _, want := range []string{"scheduled-tasks/*/SKILL.md", "projects/*/*.jsonl"} {
		found := false
		for _, r := range tool.Reads {
			found = found || strings.HasSuffix(r.Key, want)
		}
		if !found {
			t.Errorf("no read of %s", want)
		}
	}
	if !strings.Contains(tool.Reads[0].What, "256 KiB") || !strings.Contains(tool.Reads[1].What, "3,000") {
		t.Errorf("the limits are not the code's: %q / %q", tool.Reads[0].What, tool.Reads[1].What)
	}
	if len(Usage("linux", poller.UsageCadence()).Files) != 1 {
		t.Error("Linux has no app bundle to read")
	}
}
