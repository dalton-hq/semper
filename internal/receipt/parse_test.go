package receipt

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// designExample is the receipt from DESIGN 6.1.
const designExample = `{"v":1,"duty":"blog-daily","status":"ok","summary":"Drafted a post on OOMKilled triage and opened a PR","artifacts":[{"kind":"github_pr","url":"https://github.com/org/site/pull/142","title":"OOMKilled triage"}],"needs":null}`

// okJSON is the smallest valid receipt.
const okJSON = `{"v":1,"status":"ok","summary":"Done"}`

var okReceipt = Receipt{V: 1, Status: StatusOK, Summary: "Done"}

func ptr(s string) *string { return &s }

// block wraps a payload in a semper-receipt fenced block.
func block(payload string) string { return "```semper-receipt\n" + payload + "\n```" }

// withSummary is a valid receipt JSON with the given status and summary.
func withSummary(status, summary string) string {
	return fmt.Sprintf(`{"v":1,"status":%q,"summary":%q}`, status, summary)
}

// artifactList is a JSON list of n artifacts and the artifacts it decodes to.
func artifactList(n int) (string, []Artifact) {
	items := make([]string, n)
	want := make([]Artifact, n)
	for i := range items {
		u := fmt.Sprintf("https://github.com/org/site/pull/%d", i+1)
		items[i] = fmt.Sprintf(`{"kind":"github_pr","url":%q}`, u)
		want[i] = Artifact{Kind: "github_pr", URL: u}
	}
	return "[" + strings.Join(items, ",") + "]", want
}

// paddedJSON is a valid receipt of exactly n bytes, padded with an unknown field.
func paddedJSON(n int) string {
	const head, tail = `{"v":1,"status":"ok","summary":"Done","pad":"`, `"}`
	return head + strings.Repeat("x", n-len(head)-len(tail)) + tail
}

// show prints a receipt as JSON, so pointers read as values in failures.
func show(r *Receipt) string {
	if r == nil {
		return "nil"
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err.Error()
	}
	return string(b)
}

func TestParseValidReceipts(t *testing.T) {
	twenty, twentyWant := artifactList(20)

	tests := []struct {
		name     string
		text     string
		want     Receipt
		wantText string
	}{
		{
			name: "DESIGN 6.1 example",
			text: "Drafted the post.\n\n" + block(designExample) + "\n",
			want: Receipt{
				V: 1, Status: StatusOK, Summary: "Drafted a post on OOMKilled triage and opened a PR",
				Duty:      ptr("blog-daily"),
				Artifacts: []Artifact{{Kind: "github_pr", URL: "https://github.com/org/site/pull/142", Title: "OOMKilled triage"}},
			},
			wantText: "Drafted the post.",
		},
		{"only the required fields", block(okJSON), okReceipt, ""},
		{"status partial", block(withSummary("partial", "Half done")), Receipt{V: 1, Status: StatusPartial, Summary: "Half done"}, ""},
		{"status failed", block(withSummary("failed", "Build broke")), Receipt{V: 1, Status: StatusFailed, Summary: "Build broke"}, ""},
		{
			name:     "status blocked with needs",
			text:     block(`{"v":1,"status":"blocked","summary":"Need a decision","needs":"Publish now or wait for review?"}`),
			want:     Receipt{V: 1, Status: StatusBlocked, Summary: "Need a decision", Needs: ptr("Publish now or wait for review?")},
			wantText: "",
		},
		{
			name: "needs with status ok",
			text: block(`{"v":1,"status":"ok","summary":"Done","needs":"Check the numbers"}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "Done", Needs: ptr("Check the numbers")},
		},
		{"duty, artifacts and needs null", block(`{"v":1,"status":"ok","summary":"Done","duty":null,"artifacts":null,"needs":null}`), okReceipt, ""},
		{"empty artifact list", block(`{"v":1,"status":"ok","summary":"Done","artifacts":[]}`), okReceipt, ""},
		{
			name: "artifact without a title",
			text: block(`{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"doc","url":"https://docs.example.com/d/1"}]}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "Done", Artifacts: []Artifact{{Kind: "doc", URL: "https://docs.example.com/d/1"}}},
		},
		{
			name: "artifact title null",
			text: block(`{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"doc","url":"https://docs.example.com/d/1","title":null}]}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "Done", Artifacts: []Artifact{{Kind: "doc", URL: "https://docs.example.com/d/1"}}},
		},
		{
			name: "unknown fields are ignored",
			text: block(`{"v":1,"status":"ok","summary":"Done","mood":"great","extra":{"a":[1,2]},"artifacts":[{"kind":"issue","url":"https://github.com/org/site/issues/7","size":3}]}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "Done", Artifacts: []Artifact{{Kind: "issue", URL: "https://github.com/org/site/issues/7"}}},
		},
		{
			name: "summary of 280 characters counted in runes",
			text: block(`{"v":1,"status":"ok","summary":"` + strings.Repeat("é", 280) + `"}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: strings.Repeat("é", 280)},
		},
		{
			name: "needs of 500 characters",
			text: block(`{"v":1,"status":"blocked","summary":"Stuck","needs":"` + strings.Repeat("ü", 500) + `"}`),
			want: Receipt{V: 1, Status: StatusBlocked, Summary: "Stuck", Needs: ptr(strings.Repeat("ü", 500))},
		},
		{
			name: "20 artifacts",
			text: block(`{"v":1,"status":"ok","summary":"Done","artifacts":` + twenty + `}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "Done", Artifacts: twentyWant},
		},
		{
			name: "duty of 48 characters",
			text: block(`{"v":1,"status":"ok","summary":"Done","duty":"` + strings.Repeat("a-", 24) + `"}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "Done", Duty: ptr(strings.Repeat("a-", 24))},
		},
		{
			name: "duty with digits",
			text: block(`{"v":1,"status":"ok","summary":"Done","duty":"report-2"}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "Done", Duty: ptr("report-2")},
		},
		{
			name: "kind of 32 characters",
			text: block(`{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"` + strings.Repeat("a_", 16) + `","url":"https://example.com"}]}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "Done", Artifacts: []Artifact{{Kind: strings.Repeat("a_", 16), URL: "https://example.com"}}},
		},
		{
			name: "http URL and upper case scheme are kept as written",
			text: block(`{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"link","url":"http://localhost:8080/a"},{"kind":"link","url":"HTTPS://Example.com/B"}]}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "Done", Artifacts: []Artifact{
				{Kind: "link", URL: "http://localhost:8080/a"},
				{Kind: "link", URL: "HTTPS://Example.com/B"},
			}},
		},
		{
			name: "invalid UTF-8 becomes U+FFFD",
			text: block(`{"v":1,"status":"ok","summary":"a` + "\xff" + `b"}`),
			want: Receipt{V: 1, Status: StatusOK, Summary: "a�b"},
		},
		{"JSON over several lines", "```semper-receipt\n{\n  \"v\": 1,\n  \"status\": \"ok\",\n  \"summary\": \"Done\"\n}\n```", okReceipt, ""},
		{"tilde fence", "~~~semper-receipt\n" + okJSON + "\n~~~", okReceipt, ""},
		{"four backtick fence", "````semper-receipt\n" + okJSON + "\n````", okReceipt, ""},
		{"closing fence longer than the opening one", "```semper-receipt\n" + okJSON + "\n`````", okReceipt, ""},
		{"fence indented three spaces", "   ```semper-receipt\n   " + okJSON + "\n   ```", okReceipt, ""},
		{"info string with spaces and more words", "``` semper-receipt json \n" + okJSON + "\n```", okReceipt, ""},
		{"CRLF line endings", "Done.\r\n\r\n```semper-receipt\r\n" + okJSON + "\r\n```\r\n", okReceipt, "Done."},
		{"unclosed block runs to the end", "Done.\n\n```semper-receipt\n" + okJSON + "\n", okReceipt, "Done."},
		{"prefix line", "Done.\nSEMPER-RECEIPT " + okJSON, okReceipt, "Done."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.text)
			if !got.Found || got.ParseError != "" || got.Receipt == nil {
				t.Fatalf("Parse = found %v, error %q, receipt %s; want a valid receipt", got.Found, got.ParseError, show(got.Receipt))
			}
			if !reflect.DeepEqual(*got.Receipt, tt.want) {
				t.Errorf("receipt = %s\nwant      %s", show(got.Receipt), show(&tt.want))
			}
			if got.Text != tt.wantText {
				t.Errorf("text = %q, want %q", got.Text, tt.wantText)
			}
		})
	}
}

func TestParseInvalidReceipts(t *testing.T) {
	twentyOne, _ := artifactList(21)
	goodArtifact := `{"kind":"github_pr","url":"https://github.com/org/site/pull/1"}`

	tests := []struct {
		name    string
		payload string
		wantErr string
	}{
		{"not JSON", `{"v":1,"status":"ok"`, "receipt unreadable: not valid JSON"},
		{"empty block", ``, "receipt unreadable: not valid JSON"},
		{"plain text", `Done, all good.`, "receipt unreadable: not valid JSON"},
		{"two JSON objects", okJSON + okJSON, "receipt unreadable: not valid JSON"},
		{"JSON list", `[` + okJSON + `]`, "receipt unreadable: not a JSON object"},
		{"JSON string", `"ok"`, "receipt unreadable: not a JSON object"},
		{"JSON null", `null`, "receipt unreadable: not a JSON object"},

		{"missing v", `{"status":"ok","summary":"Done"}`, "receipt unreadable: v is missing"},
		{"v null", `{"v":null,"status":"ok","summary":"Done"}`, "receipt unreadable: v is missing"},
		{"v is 2", `{"v":2,"status":"ok","summary":"Done"}`, "receipt unreadable: v must be 1"},
		{"v is 0", `{"v":0,"status":"ok","summary":"Done"}`, "receipt unreadable: v must be 1"},
		{"v is a string", `{"v":"1","status":"ok","summary":"Done"}`, "receipt unreadable: v must be 1"},
		{"v is 1.0", `{"v":1.0,"status":"ok","summary":"Done"}`, "receipt unreadable: v must be 1"},
		{"V in capitals is not v", `{"V":1,"status":"ok","summary":"Done"}`, "receipt unreadable: v is missing"},

		{"missing status", `{"v":1,"summary":"Done"}`, "receipt unreadable: status is missing"},
		{"status not in the list", `{"v":1,"status":"done","summary":"Done"}`, "receipt unreadable: status must be ok, partial, failed or blocked"},
		{"status in capitals", `{"v":1,"status":"OK","summary":"Done"}`, "receipt unreadable: status must be ok, partial, failed or blocked"},
		{"status empty", `{"v":1,"status":"","summary":"Done"}`, "receipt unreadable: status must be ok, partial, failed or blocked"},
		{"status is a number", `{"v":1,"status":1,"summary":"Done"}`, "receipt unreadable: status must be ok, partial, failed or blocked"},

		{"missing summary", `{"v":1,"status":"ok"}`, "receipt unreadable: summary is missing"},
		{"summary null", `{"v":1,"status":"ok","summary":null}`, "receipt unreadable: summary is missing"},
		{"summary empty", `{"v":1,"status":"ok","summary":""}`, "receipt unreadable: summary must be text of 1 to 280 characters"},
		{"summary of 281 characters", `{"v":1,"status":"ok","summary":"` + strings.Repeat("é", 281) + `"}`, "receipt unreadable: summary must be text of 1 to 280 characters"},
		{"summary is a number", `{"v":1,"status":"ok","summary":42}`, "receipt unreadable: summary must be text of 1 to 280 characters"},

		{"duty empty", `{"v":1,"status":"ok","summary":"Done","duty":""}`, "receipt unreadable: duty must be null or a slug of 1 to 48 characters: a-z, 0-9 and -"},
		{"duty with capitals", `{"v":1,"status":"ok","summary":"Done","duty":"Blog-Daily"}`, "receipt unreadable: duty must be null or a slug of 1 to 48 characters: a-z, 0-9 and -"},
		{"duty with an underscore", `{"v":1,"status":"ok","summary":"Done","duty":"blog_daily"}`, "receipt unreadable: duty must be null or a slug of 1 to 48 characters: a-z, 0-9 and -"},
		{"duty with a space", `{"v":1,"status":"ok","summary":"Done","duty":"blog daily"}`, "receipt unreadable: duty must be null or a slug of 1 to 48 characters: a-z, 0-9 and -"},
		{"duty of 49 characters", `{"v":1,"status":"ok","summary":"Done","duty":"` + strings.Repeat("a", 49) + `"}`, "receipt unreadable: duty must be null or a slug of 1 to 48 characters: a-z, 0-9 and -"},
		{"duty is a number", `{"v":1,"status":"ok","summary":"Done","duty":7}`, "receipt unreadable: duty must be null or a slug of 1 to 48 characters: a-z, 0-9 and -"},

		{"artifacts is an object", `{"v":1,"status":"ok","summary":"Done","artifacts":{}}`, "receipt unreadable: artifacts must be a list"},
		{"artifacts is a string", `{"v":1,"status":"ok","summary":"Done","artifacts":"none"}`, "receipt unreadable: artifacts must be a list"},
		{"21 artifacts", `{"v":1,"status":"ok","summary":"Done","artifacts":` + twentyOne + `}`, "receipt unreadable: more than 20 artifacts"},
		{"artifact is a string", `{"v":1,"status":"ok","summary":"Done","artifacts":["https://github.com"]}`, "receipt unreadable: artifact 1 must be an object"},
		{"artifact is null", `{"v":1,"status":"ok","summary":"Done","artifacts":[null]}`, "receipt unreadable: artifact 1 must be an object"},
		{"second artifact without url", `{"v":1,"status":"ok","summary":"Done","artifacts":[` + goodArtifact + `,{"kind":"doc"}]}`, "receipt unreadable: artifact 2: url is missing"},
		{"artifact url null", `{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"doc","url":null}]}`, "receipt unreadable: artifact 1: url is missing"},
		{"artifact url is a number", `{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"doc","url":5}]}`, "receipt unreadable: artifact 1: url must be an http or https link"},
		{"artifact without kind", `{"v":1,"status":"ok","summary":"Done","artifacts":[{"url":"https://github.com"}]}`, "receipt unreadable: artifact 1: kind is missing"},
		{"kind empty", `{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"","url":"https://github.com"}]}`, "receipt unreadable: artifact 1: kind must be 1 to 32 characters: a-z and _"},
		{"kind with capitals", `{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"GitHub_PR","url":"https://github.com"}]}`, "receipt unreadable: artifact 1: kind must be 1 to 32 characters: a-z and _"},
		{"kind with a hyphen", `{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"github-pr","url":"https://github.com"}]}`, "receipt unreadable: artifact 1: kind must be 1 to 32 characters: a-z and _"},
		{"kind of 33 characters", `{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"` + strings.Repeat("a", 33) + `","url":"https://github.com"}]}`, "receipt unreadable: artifact 1: kind must be 1 to 32 characters: a-z and _"},
		{"kind is a number", `{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":1,"url":"https://github.com"}]}`, "receipt unreadable: artifact 1: kind must be 1 to 32 characters: a-z and _"},
		{"title is a number", `{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"doc","url":"https://github.com","title":5}]}`, "receipt unreadable: artifact 1: title must be text"},

		{"needs of 501 characters", `{"v":1,"status":"blocked","summary":"Stuck","needs":"` + strings.Repeat("ü", 501) + `"}`, "receipt unreadable: needs must be null or text of at most 500 characters"},
		{"needs is a number", `{"v":1,"status":"blocked","summary":"Stuck","needs":5}`, "receipt unreadable: needs must be null or text of at most 500 characters"},
		{"needs is a list", `{"v":1,"status":"blocked","summary":"Stuck","needs":["a"]}`, "receipt unreadable: needs must be null or text of at most 500 characters"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse("Report.\n\n" + block(tt.payload))
			if !got.Found {
				t.Fatal("Found = false, want true")
			}
			if got.Receipt != nil {
				t.Errorf("receipt = %s, want nil", show(got.Receipt))
			}
			if got.ParseError != tt.wantErr {
				t.Errorf("ParseError = %q, want %q", got.ParseError, tt.wantErr)
			}
			if got.Text != "Report." {
				t.Errorf("text = %q, want %q", got.Text, "Report.")
			}
		})
	}
}

func TestSecurityArtifactURLsMustBeHTTP(t *testing.T) {
	const wantErr = "receipt unreadable: artifact 1: url must be an http or https link"
	tests := []struct {
		url   string
		valid bool
	}{
		{"https://github.com/org/site/pull/142", true},
		{"http://localhost:8080/x", true},
		{"HTTPS://GITHUB.COM/x", true},
		{"javascript:alert(1)", false},
		{"JavaScript:alert(1)", false},
		{"javascript://github.com/%0Aalert(1)", false},
		{"data:text/html,<script>alert(1)</script>", false},
		{"vbscript:msgbox(1)", false},
		{"file:///etc/passwd", false},
		{"ftp://example.com/file", false},
		{"mailto:someone@example.com", false},
		{"github.com/org/site/pull/142", false},
		{"//github.com/org/site", false},
		{"/org/site/pull/142", false},
		{"https:github.com", false},
		{"https://", false},
		{" https://github.com", false},
		{"https://git hub.com", false},
		{"https://github.com/\n", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			u, err := json.Marshal(tt.url)
			if err != nil {
				t.Fatal(err)
			}
			got := Parse(block(`{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"link","url":` + string(u) + `}]}`))
			if tt.valid {
				if got.Receipt == nil {
					t.Fatalf("ParseError = %q, want a valid receipt", got.ParseError)
				}
				if got.Receipt.Artifacts[0].URL != tt.url {
					t.Errorf("url = %q, want %q", got.Receipt.Artifacts[0].URL, tt.url)
				}
				return
			}
			if got.Receipt != nil || got.ParseError != wantErr {
				t.Errorf("Parse = receipt %s, error %q; want error %q", show(got.Receipt), got.ParseError, wantErr)
			}
		})
	}
}

func TestSecurityOversizeReceiptIsRefused(t *testing.T) {
	const tooLarge = "receipt unreadable: larger than 8192 bytes"
	tests := []struct {
		name    string
		text    string
		size    int
		wantErr string
	}{
		{"8192 bytes in a block", block(paddedJSON(8192)), 8192, ""},
		{"8192 bytes with blank lines around it", "```semper-receipt\n\n  " + paddedJSON(8192) + "  \n\n```", 8192, ""},
		{"8193 bytes in a block", block(paddedJSON(8193)), 8193, tooLarge},
		{"8192 bytes on a prefix line", "SEMPER-RECEIPT " + paddedJSON(8192), 8192, ""},
		{"8193 bytes on a prefix line", "SEMPER-RECEIPT " + paddedJSON(8193), 8193, tooLarge},
		{"1 MiB in a block", block(paddedJSON(1 << 20)), 1 << 20, tooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if n := len(paddedJSON(tt.size)); n != tt.size {
				t.Fatalf("test payload is %d bytes, want %d", n, tt.size)
			}
			got := Parse(tt.text)
			if !got.Found {
				t.Fatal("Found = false, want true")
			}
			if got.ParseError != tt.wantErr {
				t.Errorf("ParseError = %q, want %q", got.ParseError, tt.wantErr)
			}
			if (got.Receipt != nil) != (tt.wantErr == "") {
				t.Errorf("receipt = %s, want one only when there is no error", show(got.Receipt))
			}
			if got.Text != "" {
				t.Errorf("text has %d bytes, want the block removed", len(got.Text))
			}
		})
	}
}

// TestSecurityParseErrorsNeverEchoTheReceipt: the error is stored on the run
// and shown, so it names the rule and never copies what the bot wrote.
func TestSecurityParseErrorsNeverEchoTheReceipt(t *testing.T) {
	const marker = "tok-7f3a9c2e5b1d"
	payloads := []string{
		`{"v":1,"status":"ok","summary":"Done","api_key":"` + marker + `"`,
		`{"v":"` + marker + `","status":"ok","summary":"Done"}`,
		`{"v":1,"status":"` + marker + `","summary":"Done"}`,
		`{"v":1,"status":"ok","summary":"` + marker + strings.Repeat("x", 300) + `"}`,
		`{"v":1,"status":"ok","summary":"Done","duty":"` + marker + `_"}`,
		`{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"` + marker + `","url":"https://github.com"}]}`,
		`{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"doc","url":"javascript:` + marker + `"}]}`,
		`{"v":1,"status":"blocked","summary":"Done","needs":"` + marker + strings.Repeat("x", 500) + `"}`,
		`["` + marker + `"]`,
		marker,
	}
	for i, p := range payloads {
		got := Parse(block(p))
		if got.ParseError == "" {
			t.Errorf("payload %d: no parse error, want one", i)
		}
		if strings.Contains(got.ParseError, marker) || strings.Contains(got.Text, marker) {
			t.Errorf("payload %d: receipt content leaked: error %q, text %q", i, got.ParseError, got.Text)
		}
	}
}

func TestParseFindsTheLastReceipt(t *testing.T) {
	first, second := withSummary("ok", "First"), withSummary("partial", "Second")
	tests := []struct {
		name     string
		text     string
		want     *Receipt
		wantErr  string
		wantText string
	}{
		{
			name:     "two blocks",
			text:     block(first) + "\n\nMore work.\n\n" + block(second),
			want:     &Receipt{V: 1, Status: StatusPartial, Summary: "Second"},
			wantText: "More work.",
		},
		{
			name:     "a valid block then an unreadable one",
			text:     block(first) + "\n\n" + block(`{"v":2}`),
			wantErr:  "receipt unreadable: v must be 1",
			wantText: "",
		},
		{
			name: "an unreadable block then a valid one",
			text: block(`{"v":2}`) + "\n" + block(second),
			want: &Receipt{V: 1, Status: StatusPartial, Summary: "Second"},
		},
		{
			name: "a block then a prefix line",
			text: block(first) + "\nSEMPER-RECEIPT " + second,
			want: &Receipt{V: 1, Status: StatusPartial, Summary: "Second"},
		},
		{
			name: "a prefix line then a block",
			text: "SEMPER-RECEIPT " + second + "\n" + block(first),
			want: &Receipt{V: 1, Status: StatusOK, Summary: "First"},
		},
		{
			name:     "three prefix lines",
			text:     "SEMPER-RECEIPT " + first + "\nText.\nSEMPER-RECEIPT " + second + "\nSEMPER-RECEIPT " + withSummary("failed", "Third"),
			want:     &Receipt{V: 1, Status: StatusFailed, Summary: "Third"},
			wantText: "Text.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.text)
			if !got.Found {
				t.Fatal("Found = false, want true")
			}
			if !reflect.DeepEqual(got.Receipt, tt.want) {
				t.Errorf("receipt = %s, want %s", show(got.Receipt), show(tt.want))
			}
			if got.ParseError != tt.wantErr {
				t.Errorf("ParseError = %q, want %q", got.ParseError, tt.wantErr)
			}
			if got.Text != tt.wantText {
				t.Errorf("text = %q, want %q", got.Text, tt.wantText)
			}
		})
	}
}

func TestParsePrefixLineFallback(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		want     *Receipt
		wantErr  string
		wantText string
	}{
		{"at the end", "Done.\nSEMPER-RECEIPT " + okJSON, &okReceipt, "", "Done."},
		{"with CRLF", "Done.\r\nSEMPER-RECEIPT " + okJSON + "\r\n", &okReceipt, "", "Done."},
		{"with spaces after the JSON", "SEMPER-RECEIPT " + okJSON + "  ", &okReceipt, "", ""},
		{"in the middle", "A\nSEMPER-RECEIPT " + okJSON + "\nB", &okReceipt, "", "A\nB"},
		{"bad JSON", "Done.\nSEMPER-RECEIPT {", nil, "receipt unreadable: not valid JSON", "Done."},
		{"nothing after the prefix", "SEMPER-RECEIPT ", nil, "receipt unreadable: not valid JSON", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.text)
			if !got.Found {
				t.Fatal("Found = false, want true")
			}
			if !reflect.DeepEqual(got.Receipt, tt.want) {
				t.Errorf("receipt = %s, want %s", show(got.Receipt), show(tt.want))
			}
			if got.ParseError != tt.wantErr {
				t.Errorf("ParseError = %q, want %q", got.ParseError, tt.wantErr)
			}
			if got.Text != tt.wantText {
				t.Errorf("text = %q, want %q", got.Text, tt.wantText)
			}
		})
	}
}

func TestParseIgnoresTextThatIsNotAReceipt(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{"empty message", ""},
		{"plain text", "Drafted the post and opened a PR.\n\n\n"},
		{"json block", "```json\n" + okJSON + "\n```\n"},
		{"untagged block", "```\n" + okJSON + "\n```"},
		{"info string semper-receipts", "```semper-receipts\n" + okJSON + "\n```"},
		{"info string in capitals", "```SEMPER-RECEIPT\n" + okJSON + "\n```"},
		{"semper-receipt is not the first word", "```json semper-receipt\n" + okJSON + "\n```"},
		{"backticks on one line", "```semper-receipt " + okJSON + "```"},
		{"inside a longer fence", "````markdown\n" + block(okJSON) + "\n````"},
		{"inside a tilde fence", "~~~\n" + block(okJSON) + "\n~~~"},
		{"indented four spaces", "    ```semper-receipt\n    " + okJSON + "\n    ```"},
		{"in a block quote", "> ```semper-receipt\n> " + okJSON + "\n> ```"},
		{"prefix without the space", "SEMPER-RECEIPT" + okJSON},
		{"prefix in lower case", "semper-receipt " + okJSON},
		{"prefix not at the start of the line", "Receipt: SEMPER-RECEIPT " + okJSON},
		{"prefix line indented", "  SEMPER-RECEIPT " + okJSON},
		{"prefix line inside a code block", "```text\nSEMPER-RECEIPT " + okJSON + "\n```"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.text)
			if got.Found || got.Receipt != nil || got.ParseError != "" {
				t.Errorf("Parse = found %v, receipt %s, error %q; want nothing found", got.Found, show(got.Receipt), got.ParseError)
			}
			if got.Text != tt.text {
				t.Errorf("text = %q, want it unchanged", got.Text)
			}
		})
	}
}

func TestParseStripsReceiptsFromText(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		wantText string
	}{
		{"after a blank line", "Done.\n\n" + block(okJSON) + "\n", "Done."},
		{"right after the text", "Done.\n" + block(okJSON), "Done."},
		{"in the middle", "Before.\n\n" + block(okJSON) + "\n\nAfter.", "Before.\n\nAfter."},
		{"in the middle with many blank lines", "Before.\n\n" + block(okJSON) + "\n\n\n\nAfter.", "Before.\n\nAfter."},
		{"in the middle without blank lines", "Before.\n" + block(okJSON) + "\nAfter.", "Before.\nAfter."},
		{"first", block(okJSON) + "\n\nHello.", "Hello."},
		{"the whole message", block(okJSON), ""},
		{"two receipts", "A\n\n" + block(okJSON) + "\n\nB\n\n" + block(okJSON), "A\n\nB"},
		{"an unreadable receipt", "A\n\n```semper-receipt\nnot json\n```", "A"},
		{"an unclosed block", "A\n\n```semper-receipt\n" + okJSON + "\nmore", "A"},
		{"a prefix line", "A\nSEMPER-RECEIPT " + okJSON + "\n\nB", "A\n\nB"},
		{
			"other code blocks stay",
			"Code:\n\n```go\nfmt.Println(1)\n```\n\n" + block(okJSON),
			"Code:\n\n```go\nfmt.Println(1)\n```",
		},
		{
			"a receipt quoted in another block stays",
			"Example:\n\n````\n" + block(okJSON) + "\n````\n\n" + block(okJSON),
			"Example:\n\n````\n" + block(okJSON) + "\n````",
		},
		{"CRLF", "A\r\n\r\n```semper-receipt\r\n" + okJSON + "\r\n```\r\n\r\nB\r\n", "A\r\n\r\nB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.text)
			if !got.Found {
				t.Fatal("Found = false, want true")
			}
			if got.Text != tt.wantText {
				t.Errorf("text = %q, want %q", got.Text, tt.wantText)
			}
		})
	}
}

func TestParseMalformedInputNeverPanics(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		wantErr  string
		wantText string
	}{
		{"opening fence only", "```semper-receipt", "receipt unreadable: not valid JSON", ""},
		{"empty block", "```semper-receipt\n```", "receipt unreadable: not valid JSON", ""},
		{"unclosed object in an unclosed block", "Hi\n~~~semper-receipt\n{\n", "receipt unreadable: not valid JSON", "Hi"},
		{"binary junk", "```semper-receipt\n\x00\xff\xfe\n```", "receipt unreadable: not valid JSON", ""},
		{"truncated string", block(`{"v":1,"status":"ok","summary":"Do`), "receipt unreadable: not valid JSON", ""},
		{"trailing comma", block(`{"v":1,"status":"ok","summary":"Done",}`), "receipt unreadable: not valid JSON", ""},
		{"single quotes", block(`{'v':1,'status':'ok','summary':'Done'}`), "receipt unreadable: not valid JSON", ""},
		{"deep nesting", block(strings.Repeat("[", 4000) + strings.Repeat("]", 4000)), "receipt unreadable: not a JSON object", ""},
		{"unbalanced nesting", block(strings.Repeat("{\"a\":", 1000)), "receipt unreadable: not valid JSON", ""},
		{"many opening fences", strings.Repeat("```semper-receipt\n", 400), "receipt unreadable: not valid JSON", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.text)
			if !got.Found {
				t.Fatal("Found = false, want true")
			}
			if got.Receipt != nil {
				t.Errorf("receipt = %s, want nil", show(got.Receipt))
			}
			if got.ParseError != tt.wantErr {
				t.Errorf("ParseError = %q, want %q", got.ParseError, tt.wantErr)
			}
			if got.Text != tt.wantText {
				t.Errorf("text = %q, want %q", got.Text, tt.wantText)
			}
		})
	}
}

func TestReadsTheMarkersOlderSkillsTaught(t *testing.T) {
	// A bot keeps the skill it was taught until someone updates it, so the
	// markers from before a rename stay readable (DECISIONS 070).
	saveInfo, savePrefix := formerInfoStrings, formerLinePrefixes
	t.Cleanup(func() { formerInfoStrings, formerLinePrefixes = saveInfo, savePrefix })
	formerInfoStrings = append(formerInfoStrings, "old-receipt")
	formerLinePrefixes = append(formerLinePrefixes, "OLD-RECEIPT ")

	for name, msg := range map[string]string{
		"the current block":  "Done.\n\n" + block(okJSON),
		"a former block":     "Done.\n\n```old-receipt\n" + okJSON + "\n```",
		"a former line":      "Done.\nOLD-RECEIPT " + okJSON,
		"the shipped former": "Done.\n\n```orus-receipt\n" + okJSON + "\n```", // rename:keep
		"its line":           "Done.\nORUS-RECEIPT " + okJSON,                 // rename:keep
	} {
		got := Parse(msg)
		if !got.Found || !reflect.DeepEqual(got.Receipt, &okReceipt) || got.Text != "Done." {
			t.Errorf("%s: found %v, receipt %s, text %q", name, got.Found, show(got.Receipt), got.Text)
		}
	}
	if got := Parse("Done.\n\n```other-receipt\n" + okJSON + "\n```"); got.Found {
		t.Error("an unknown marker was read as a receipt")
	}
}
