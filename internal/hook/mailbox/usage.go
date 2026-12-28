package mailbox

import (
	"strconv"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/usage"
)

// UsageTool is the mailboxes' id on Settings, Usage (DECISIONS 183).
const UsageTool = "mailboxes"

// The calls a watcher counts, by the IMAP command it sends.
const (
	callLogin  = "LOGIN"
	callSelect = "EXAMINE"
	callList   = "UID FETCH (ENVELOPE)"
	callBody   = "UID FETCH (BODY.PEEK[])"
	callIdle   = "IDLE"
	callLogout = "LOGOUT"
)

// Usage is what the mailbox watchers do, for Settings, Usage.
func Usage() usage.Tool {
	return usage.Tool{
		ID:      UsageTool,
		Name:    "Mailboxes for hooks",
		Section: usage.Semper,
		Connects: "IMAP over TLS on port 993 to each mailbox you connected in Settings, Mailboxes, and only there. " +
			"The server's certificate is always checked for the mailbox's own host. Read only: it opens folders with EXAMINE and reads with BODY.PEEK, so nothing is marked read.",
		Hosts:  []usage.Host{{Host: "Your mailbox's IMAP host (imap.gmail.com, imap.mail.me.com, ...)", What: "Your address and app password to sign in, then reads of new mail in the folders your hooks watch."}},
		SignIn: "An app password you paste in Settings, Mailboxes. Semper signs in once to check it, then keeps it in the keychain.",
		Reads: []usage.Call{
			{Key: callLogin, What: "Signs in with your address and app password.", When: "When a watcher connects: at start, after a drop, after sleep."},
			{Key: callSelect, What: "Opens a folder a hook watches, read only.", When: "When a watcher connects."},
			{Key: callList, What: "Who sent each new message, by UID past the last one read.", When: "When the server says mail arrived (IDLE), every 10 min anyway, or every 30 s on a server without IDLE."},
			{Key: callBody, What: "The first 512 KB of a new message whose sender a hook names, without marking it read.", When: "For each new message a hook's sender matches."},
			{Key: callIdle, What: "Waits for the server to say new mail arrived.", When: "Between reads, renewed every 28 min."},
			{Key: callLogout, What: "Signs out after checking a new app password.", When: "When you connect a mailbox."},
		},
		Never: []usage.Never{
			{Key: "Moving, deleting, flagging or sending mail", Why: "Folders are opened read only, and Semper has no code that writes to a mailbox."},
			{Key: "Mail no hook matches", Why: "Its sender is read to check the rules, then it is skipped: nothing of it is kept."},
			{Key: "Attachments", Why: "Only their names are kept and sent, never the files."},
			{Key: "Your Google, Apple or other account password", Why: "Only an app password, which you can revoke on its own."},
		},
		Inbound: []usage.Inbound{{Address: "127.0.0.1:" + strconv.Itoa(config.DefaultHooksPort) + "/hooks/<hook id>",
			Who: "A service you pasted a webhook hook's URL into, once it can reach this computer.",
			Key: "Each delivery needs the hook's own Standard Webhooks signature, made with its secret, less than 5 minutes old."}},
		Keychain: []usage.Secret{
			{Service: config.KeychainService, Item: config.MailPasswordPrefix + "<mailbox id>", What: "A mailbox's app password."},
			{Service: config.KeychainService, Item: config.HookSecretPrefix + "<hook id>", What: "A webhook hook's secret."},
			{Service: config.KeychainService, Item: config.HookBoundaryKeyItem, What: "The key that makes the fence around each email or delivery an agent gets."},
		},
		Note: "Hooks send only what their rule matches, to the one agent each names, within its limits. Pause one, or all, in one click.",
	}
}
