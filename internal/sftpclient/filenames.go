package sftpclient

import "motty/internal/charset"

// SetFilenameEncoding names the encoding the server's file names are in, one
// of charset.Encodings; "" is UTF-8. A folder transfer uses it where a name
// crosses between this computer and the server: the names below a downloaded
// folder become this computer's names in their decoded form, and the names
// below an uploaded folder are written in the server's encoding. Paths a
// caller passes are the server's bytes already and are used as they are. It
// applies to transfers that start after the call.
func (worker *Worker) SetFilenameEncoding(name string) {
	worker.filenames.Store(&name)
}

func (worker *Worker) filenameEncoding() string {
	if name := worker.filenames.Load(); name != nil {
		return *name
	}
	return ""
}

// localRelative is the path below a download's local root for a path read
// below its remote root, or a remote link's target as text for this computer.
func (worker *Worker) localRelative(remote string) string {
	return charset.DecodeFilename(remote, worker.filenameEncoding())
}

// remoteRelative is the path below an upload's remote root for a path below
// its local root, or a local link's target as the server writes it.
func (worker *Worker) remoteRelative(local string) (string, error) {
	return charset.EncodeFilename(local, worker.filenameEncoding())
}
