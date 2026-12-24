package remotetools

import "strings"

// missingContainerCLI reports that no supported engine could be started. A
// server with only one of them prints that engine's own "not found" line, so
// every CLI name is recognized.
func missingContainerCLI(output []byte) bool {
	text := strings.ToLower(strings.TrimSpace(string(output)))
	if strings.Contains(text, "motty-docker-missing") {
		return true
	}
	for _, name := range [...]string{"docker", "podman", "nerdctl", "crictl"} {
		if strings.Contains(text, name+": command not found") || strings.Contains(text, name+": not found") ||
			strings.Contains(text, name+": no such file or directory") || strings.Contains(text, "exec: \""+name+"\": executable file not found") {
			return true
		}
	}
	return false
}

// containerPermissionDenied reports the engine's own refusal of the login
// user's access to its socket, in the wording of Docker (both its API and
// daemon-socket forms), Podman and containerd.
func containerPermissionDenied(message string) bool {
	text := strings.ToLower(message)
	if !strings.Contains(text, "permission denied") {
		return false
	}
	return strings.Contains(text, "docker.sock") || strings.Contains(text, "podman.sock") ||
		strings.Contains(text, "containerd.sock") || strings.Contains(text, "crio.sock") ||
		strings.Contains(text, "docker daemon socket") || strings.Contains(text, "docker api")
}
