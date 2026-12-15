package spice

// inputsState is the inputs channel. Input messages are sent by Client's
// Key*/Mouse* methods; the channel's own messages only report keyboard
// modifiers and acknowledge motion, which need no reply here.
type inputsState struct {
	client *Client
	cc     *channelConn
}

func newInputsState(client *Client, cc *channelConn) *inputsState {
	return &inputsState{client: client, cc: cc}
}

func (in *inputsState) handle(typ uint16, _ []byte) error {
	switch typ {
	case msgInputsInit, msgInputsKeyModifiers, msgInputsMouseMotionAck:
		// Modifiers are tracked by the backend from the keys it sends, and
		// motion is not throttled so there is nothing to resend on an ack.
	}
	return nil
}
