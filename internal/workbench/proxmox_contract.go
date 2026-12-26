package workbench

// proxmoxServer stores only a credential reference. URL includes the HTTPS
// scheme, explicit port if needed, and optional reverse proxy base path.
type proxmoxServer struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	URL             string `json:"url"`
	User            string `json:"user"` // user@realm
	Credential      string `json:"credential"`
	TokenID         string `json:"tokenID,omitempty"`     // token name only, empty for password
	Fingerprint     string `json:"fingerprint,omitempty"` // SHA-256 hex, no separators
	SPICEProxy      string `json:"spiceProxy,omitempty"`  // optional host:port
	DefaultProtocol string `json:"defaultProtocol"`       // "auto", "vnc" or "spice"
}
