package secrets

import "testing"

func TestLooksLikeCredential(t *testing.T) {
	reg := NewRegistry()
	reg.Add("registered-secret-value-123")
	for _, tt := range []struct {
		text string
		want bool
	}{
		{"You are working on the v2 launch. Answer in one paragraph.", false},
		{"Freeze deploys until Monday.", false},
		{"Use the password field on the form, not the email one.", false},
		{"the key point is speed", false},
		{"Authorization: Bearer abc.def-ghi", true},
		{"use sk-ant-api03-abcdefghijklmnopqrstu to call it", true},
		{"token ghp_abcdefghijklmnopqrstuvwxyz0123456789", true},
		{"github_pat_11ABCDEFG0123456789_abcdefghijklmnop", true},
		{"slack xoxb-1234567890-abcdefghij", true},
		{"AKIAIOSFODNN7EXAMPLE is the key id", true},
		{"-----BEGIN OPENSSH PRIVATE KEY-----", true},
		{"password: hunter2", true},
		{"api_key=0123456789abcdef", true},
		{"the secret is registered-secret-value-123", true},
		// A secret by its name, at the end of a longer one (DECISIONS 357).
		{"DB_PASSWORD=hunter2", true},
		{"AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI", true},
		{"AWS_ACCESS_KEY_ID: abc", true},
		{"export GH_TOKEN=abc", true},
		{"SECRET_KEY_BASE=abc", true},
		{"MYSQL_PWD=abc", true},
		{`{"password": "hunter2"}`, true},
		{`clientSecret: 'abc',`, true},
		{`"accessToken" : "abc"`, true},
		{"postgres://app:hunter2@db.example.com/app", true},
		{"redis://:hunter2@localhost:6379", true},
		{"Authorization: Basic dXNlcjpwYXNz", true},
		{"+ mysqldump --password hunter2 shop", true},
		{"password: correct horse battery", true},
		{"password=got-you-9", true},
		{"--password swordfish --host db", true},
		{"token: got 3 of ghp_abcdefghijklmnopqrstuvwxyz0123456789", true},
		{"tokenizer ok, token=abc123def", true},
		{"max_token=4096 api_key=abc123", true},
		{"DB_PASS=hunter2", true},
		{"SMTP_PASS: hunter2", true},
		{"REDIS_AUTH=hunter2x", true},
		{"+ curl -s -u app:hunter2 https://example.com", true},
		{"curl --user app:hunter2 https://example.com", true},
		{"mysqldump -h db -phunter2 shop", true},
		{"<password>hunter2</password>", true},
		{"<db-password type='x'>hunter2</db-password>", true},
		{"https://hooks." + "slack.com/services/T000/B000/abcdef", true},
		{"https://discord" + ".com/api/webhooks/123/abcdef", true},
		// By its look.
		{"key sk_" + "live_abcdefghijklmnop", true},
		{"AIza" + "SyA1234567890abcdefghijklmnopqrstu", true},
		{"glpat-" + "abcdefghij1234567890", true},
		{"npm_" + "abcdefghijklmnopqrstuvwxyz0123456789", true},
		{"-----BEGIN PGP PRIVATE KEY BLOCK-----", true},
		{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.abcdefgh-ijk", true},
		// What a program says every day.
		{"total_tokens: 5120, max_tokens=4096", false},
		{"input tokens: 12", false},
		{"Found 2 secrets: none new", false},
		{"see https://example.com:8080/a@b and http://localhost:3000/", false},
		{"cloned git@github.com:example/site.git", false},
		{"key: value", false},
		{"PWD=/home/me OLDPWD=/", false},
		{"12:30 backup done, 3 keys rotated", false},
		{"cookie jar empty; author: Ada", false},
		{"FAIL: TestToken: got 3, want 4", false},
		{"Pass --password only when asked", false},
		{"Run gh with --token off", false},
		{"max_token=4096", false},
		{"docker://alpine:3.19@sha256:abcdef0123", false},
		{"cancellation_token=None", false},
		{"password: must be at least 8 characters", false},
		{"SyntaxError: Unexpected token: }", false},
		{"Invalid token: expected a string", false},
		{`{"password": null, "token": ""}`, false},
		{"require_auth=true", false},
		{"password: ***", false},
		{"token: <redacted>", false},
		{"see the docs/token: the page", false},
		{"compass=north bypass: yes", false},
		{"mysql -p shop", false},
	} {
		if got := LooksLikeCredential(tt.text, reg); got != tt.want {
			t.Errorf("LooksLikeCredential(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
	if LooksLikeCredential("ghp_abcdefghijklmnopqrstuvwxyz0123456789", nil) != true {
		t.Error("a nil registry still checks the patterns")
	}
}

func TestHideLinesKeepsTheRest(t *testing.T) {
	key := "-----BEGIN " + "PRIVATE KEY-----"
	for in, want := range map[string]string{
		"built\nshipped":                         "built\nshipped",
		"a\npassword: hunter2\nb":                "a\n" + LeftOut + "\nb",
		"token=abc\nsecret=def\nb":               LeftOut + "\nb",
		key + "\nMIIabc\n-----END X-----\nafter": LeftOut + "\nafter",
		// The end of a longer text can begin in the middle of a key.
		"MIIabc\nMIIdef\n-----END RSA PRIVATE KEY-----\nafter": LeftOut + "\nafter",
		"a\n-----END CERTIFICATE-----\nb":                      "a\n-----END CERTIFICATE-----\nb",
	} {
		if got := HideLines(in); got != want {
			t.Errorf("HideLines(%q) = %q, want %q", in, got, want)
		}
	}
}
