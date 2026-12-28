// Package receipt reads run receipts from bot messages (DESIGN 6) and holds
// the Run receipt skill that teaches bots to write them.
//
// A receipt is a fenced code block with the info string semper-receipt, or, as a
// fallback, a line that starts with "SEMPER-RECEIPT " followed by the JSON. The
// markers older skills taught are read too (DECISIONS 070). The last one in a
// message wins. Parse checks it against the DESIGN 6.1 rules,
// reports a bad one as "receipt unreadable" instead of failing, and returns
// the message text with every receipt removed, for display.
//
// The package does no I/O and reads no clock, so the reducer can call it on
// replay.
package receipt
