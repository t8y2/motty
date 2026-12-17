//go:build js

package workbench

// desktopAudioOutputAvailable reports whether the browser can play a remote
// desktop's sound. Web Audio provides an output.
func desktopAudioOutputAvailable() bool { return true }

// desktopMicrophoneAvailable reports whether the browser can capture the
// microphone for a remote desktop. getUserMedia provides it in a secure
// context; a page served over plain HTTP reports no input.
func desktopMicrophoneAvailable() bool { return true }
