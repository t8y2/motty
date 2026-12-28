package workbench

import "sync/atomic"

// notifyRelay is the wake-up a session's goroutines (its connection, shell,
// file worker and monitor) call when something changed. It is one level between
// them and the window's own Invalidate, so that a session which moves to another
// window takes its goroutines' wake-ups along: they keep calling the relay, and
// the relay now calls the new window.
type notifyRelay struct {
	target atomic.Pointer[func()]
	// call is the method value handed to goroutines; made once.
	call func()
}

func newNotifyRelay(first func()) *notifyRelay {
	relay := &notifyRelay{}
	relay.set(first)
	relay.call = func() {
		if target := relay.target.Load(); target != nil && *target != nil {
			(*target)()
		}
	}
	return relay
}

// set points the relay at a window's Invalidate.
func (relay *notifyRelay) set(target func()) { relay.target.Store(&target) }

// A workspace wakes both its main window and its current host. Calling the
// session relay as well would wake the same windows twice. A terminal's file
// panel instead follows the terminal's relay when the session moves.
func (state *State) notifyForView(session *Session, view *sftpView) func() {
	if view != nil && view.detached != nil {
		return view.invalidateDetached
	}
	return state.notifyFor(session)
}

// notifyFor is the wake-up to give a session's goroutines.
func (state *State) notifyFor(session *Session) func() {
	if session.relay == nil {
		session.relay = newNotifyRelay(state.options.Invalidate)
	}
	return session.relay.call
}
