package devicesec

// handoffDelta retains every other member exactly, and retires the old authority.
func handoffDelta(parent, next State) error {
	if _, ok := parent.Core.Member(next.Core.AuthorityID); !ok {
		return ErrInvalid
	}
	return recoveryDelta(parent, next)
}
