package receipt

// Status is how a run ended, as the bot reports it.
type Status string

const (
	StatusOK      Status = "ok"
	StatusPartial Status = "partial"
	StatusFailed  Status = "failed"
	StatusBlocked Status = "blocked"
)

// Artifact is one thing a run created or changed.
type Artifact struct {
	Kind  string `json:"kind"`
	URL   string `json:"url"` // http or https, as the bot wrote it
	Title string `json:"title,omitempty"`
}

// Receipt is a valid run receipt (DESIGN 6.1). Its JSON form is the wire
// format, so it can be stored as is.
type Receipt struct {
	V         int        `json:"v"`
	Status    Status     `json:"status"`
	Summary   string     `json:"summary"`
	Duty      *string    `json:"duty"`      // nil when missing or null
	Artifacts []Artifact `json:"artifacts"` // nil when there are none
	Needs     *string    `json:"needs"`     // nil when missing or null
}

// Result is what Parse found in one message.
type Result struct {
	// Found is true when the message has a receipt block, readable or not.
	Found bool
	// Receipt is the last receipt in the message, when it is valid.
	Receipt *Receipt
	// ParseError says why the last receipt is unreadable. It starts with
	// "receipt unreadable" and never quotes the receipt.
	ParseError string
	// Text is the message with every receipt block removed, for display.
	// It is the input unchanged when nothing was found.
	Text string
}

// Parse finds the receipt in a bot message. The last receipt block wins,
// fenced or prefix line. It never panics: a bad receipt is a ParseError.
func Parse(text string) Result {
	if !mayHoldReceipt(text) {
		return Result{Text: text}
	}
	lines := splitLines(text)
	blocks := findBlocks(lines)
	if len(blocks) == 0 {
		return Result{Text: text}
	}

	res := Result{Found: true, Text: strip(lines, blocks)}
	r, err := decode(blocks[len(blocks)-1].payload())
	if err != nil {
		res.ParseError = "receipt unreadable: " + err.Error()
		return res
	}
	res.Receipt = r
	return res
}
