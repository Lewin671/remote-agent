package agent

import "errors"

// ErrUnknownRecord distinguishes an unrecognized CLI record from metadata
// the adapter deliberately ignores. Never include the raw record in it.
var ErrUnknownRecord = errors.New("unknown CLI record type")

// UnreadSource is implemented by parsers that can tell conversation content
// they could not read from bookkeeping they do not know. The daemon asks
// after every Parse call, whether it returned an error or not: a message
// may still yield events from its readable blocks.
type UnreadSource interface {
	// Unread returns schema labels (record or block types, like
	// "assistant/fallback"; never content) for what the last Parse could
	// not read, and forgets them. The daemon sanitises the labels.
	Unread() []string
}
