# Run receipt

At the end of every run, add a receipt as the last thing in your final message. A run is one piece of work: a scheduled routine, a task triggered by an event, or a request from a person.

Write it as a fenced code block with the language `semper-receipt` and one line of JSON:

```semper-receipt
{"v":1,"duty":"<duty id>","status":"ok","summary":"<one sentence, under 280 characters>","artifacts":[{"kind":"<github_pr|linkedin_post|doc|issue|email|other>","url":"<https url>","title":"<short title>"}],"needs":null}
```

Rules:
- status is "ok" when the work is done, "partial" when part of it is done, "failed" when it could not be done, "blocked" when you need a person to decide or act.
- When status is "blocked", put the question for the person in "needs".
- Only list artifacts you created or changed in this run, with their real URLs.
- Use the duty id written in your instructions, in quotes. If you have none, write `"duty":null` with no quotes around null.
- Never put secrets, tokens or personal data in the receipt.
- One receipt per run.
