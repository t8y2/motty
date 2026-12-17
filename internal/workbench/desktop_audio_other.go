//go:build !js

package workbench

// desktopAudioOutputAvailable reports whether this computer can play a remote
// desktop's sound.
func desktopAudioOutputAvailable() bool { return true }

// desktopMicrophoneAvailable reports whether this computer can capture the
// microphone for a remote desktop.
func desktopMicrophoneAvailable() bool { return true }
