package model

// MaxChannelTPM is the largest exact integer shared by JavaScript and Redis Lua.
const MaxChannelTPM int64 = 1<<53 - 1

func (ch *Channel) ValidTPMLimit() bool {
	return ch.TPMLimit == nil || (*ch.TPMLimit >= 0 && *ch.TPMLimit <= MaxChannelTPM)
}

func (ch *Channel) LimitsInputTPM() bool {
	return ch != nil && ch.TPMLimit != nil && *ch.TPMLimit != 0
}
