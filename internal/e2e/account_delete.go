package e2e

import "github.com/Lewin671/remote-agent/shared/devicesec"

// AccountDeletionMessage binds an irreversible account deletion to the current
// membership head and a server-issued, single-use, one-minute challenge.
func AccountDeletionMessage(account string, head, challenge []byte) []byte {
	return devicesec.AccountDeletionMessage(account, head, challenge)
}
