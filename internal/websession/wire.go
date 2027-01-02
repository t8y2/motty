package websession

import (
	"errors"
	"io"
	"os"
	"time"

	"github.com/pkg/sftp"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
)

// wireSentinels lists known errors carried across the wire so errors.Is keeps
// matching on the browser side. Both EncodeError and SentinelForKind read this
// single table so the two directions cannot drift out of sync. Order matters
// when an error wraps more than one sentinel (for example TooManyAuthAttempts
// before AuthFailed).
var wireSentinels = []struct {
	kind string
	err  error
}{
	{errCanceled, sshconn.ErrCanceled},
	{errHostKeyRejected, sshconn.ErrHostKeyRejected},
	{errHostKeyChanged, sshconn.ErrHostKeyChanged},
	{errTooManyAuth, sshconn.ErrTooManyAuthAttempts},
	{errKeepAliveTimeout, sshconn.ErrKeepAliveTimeout},
	{errHandshakeTimeout, sshconn.ErrHandshakeTimeout},
	{errAuthFailed, sshconn.ErrAuthFailed},
	{errDisconnected, sshconn.ErrDisconnected},
	{errInteractiveOnly, sshconn.ErrInteractiveOnly},
	{errCommandTooLarge, sshconn.ErrCommandOutputTooLarge},
	{errCommandRefused, sshconn.ErrCommandRefused},
	{errIntegrationUnavailable, sshconn.ErrIntegrationUnavailable},
	{errIntegrationUnsupported, sshconn.ErrIntegrationUnsupported},
	{errProxyRefused, sshconn.ErrProxyRefused},
	{errKeepAliveUnsupported, sshconn.ErrKeepAliveUnsupported},
	{errPingPending, sshconn.ErrPingPending},
	{errNotShareable, sshconn.ErrNotShareable},
	{errSudoPasswordRequired, sshconn.ErrSudoPasswordRequired},
	{errSudoPasswordRefused, sshconn.ErrSudoPasswordRefused},
	{errSudoStartTimeout, sshconn.ErrSudoStartTimeout},
	{errX11Refused, sshconn.ErrX11Refused},
	{errEOF, io.EOF},
	{errNotExist, os.ErrNotExist},
	{errPermission, os.ErrPermission},
	{errExist, os.ErrExist},
}

// EncodeError turns err into a wire error, naming a known sentinel when the
// error wraps one.
func EncodeError(err error) *WireError {
	if err == nil {
		return nil
	}
	kind := ""
	for _, entry := range wireSentinels {
		if errors.Is(err, entry.err) {
			kind = entry.kind
			break
		}
	}
	if kind == "" && os.IsNotExist(err) {
		kind = errNotExist
	}
	return &WireError{Message: err.Error(), Kind: kind}
}

// Config is the serializable part of sshconn.Config. Callbacks (StoredKey,
// SecurityKeyAgent, Notify, DebugLog, TargetDialContext) stay on their side of
// the wire; the server's session service supplies its own.
type Config struct {
	Host                      string                        `json:"host"`
	Port                      uint16                        `json:"port"`
	User                      string                        `json:"user"`
	ProxyJumps                []sshconn.Endpoint            `json:"proxy_jumps,omitempty"`
	TrustTunnelHostKey        bool                          `json:"trust_tunnel_host_key,omitempty"`
	AcceptNewHostKeys         bool                          `json:"accept_new_host_keys,omitempty"`
	EndpointAcceptNewHostKeys []AcceptNewEntry              `json:"endpoint_accept_new_host_keys,omitempty"`
	IdentityFiles             []string                      `json:"identity_files,omitempty"`
	AdditionalIdentityFiles   []string                      `json:"additional_identity_files,omitempty"`
	Agent                     bool                          `json:"agent,omitempty"`
	AgentAddress              string                        `json:"agent_address,omitempty"`
	Authentication            []AuthEntry                   `json:"authentication,omitempty"`
	Relays                    []RelayEntry                  `json:"relays,omitempty"`
	Proxy                     *Proxy                        `json:"proxy,omitempty"`
	DialTimeout               time.Duration                 `json:"dial_timeout,omitempty"`
	KeepAlive                 sshconn.KeepAliveConfig       `json:"keep_alive,omitempty"`
	EndpointKeepAlive         []KeepAliveEntry              `json:"endpoint_keep_alive,omitempty"`
	InteractiveSFTP           bool                          `json:"interactive_sftp,omitempty"`
	InteractiveOnly           bool                          `json:"interactive_only,omitempty"`
	DeviceConsole             bool                          `json:"device_console,omitempty"`
	PrimaryShell              bool                          `json:"primary_shell,omitempty"`
	ProbesRefused             bool                          `json:"probes_refused,omitempty"`
	NoProbes                  bool                          `json:"no_probes,omitempty"`
	Auxiliary                 bool                          `json:"auxiliary,omitempty"`
	Algorithms                map[string]sshconn.Algorithms `json:"algorithms,omitempty"`
}

// AuthEntry is one endpoint's authentication policy. Maps with Endpoint keys
// do not encode as JSON map keys, so the wire carries slices.
type AuthEntry struct {
	Endpoint       sshconn.Endpoint       `json:"endpoint"`
	Authentication sshconn.Authentication `json:"authentication"`
}

// RelayEntry is one endpoint's shell-relay policy.
type RelayEntry struct {
	Endpoint sshconn.Endpoint `json:"endpoint"`
	Relay    sshconn.Relay    `json:"relay"`
}

// KeepAliveEntry is one endpoint's keep-alive policy.
type KeepAliveEntry struct {
	Endpoint  sshconn.Endpoint        `json:"endpoint"`
	KeepAlive sshconn.KeepAliveConfig `json:"keep_alive"`
}

// AcceptNewEntry is whether one endpoint saves a first key without asking.
type AcceptNewEntry struct {
	Endpoint  sshconn.Endpoint `json:"endpoint"`
	AcceptNew bool             `json:"accept_new"`
}

// Proxy is sshconn.Proxy without its error interface.
type Proxy struct {
	Kind     sshconn.ProxyKind `json:"kind"`
	Address  string            `json:"address,omitempty"`
	Command  string            `json:"command,omitempty"`
	Username string            `json:"username,omitempty"`
	Password string            `json:"password,omitempty"`
	Bypass   []string          `json:"bypass,omitempty"`
	Err      *WireError        `json:"err,omitempty"`
}

// ConfigFromSSH copies the serializable fields of an sshconn.Config.
func ConfigFromSSH(config sshconn.Config) Config {
	wire := Config{
		Host:                    config.Host,
		Port:                    config.Port,
		User:                    config.User,
		ProxyJumps:              config.ProxyJumps,
		TrustTunnelHostKey:      config.TrustTunnelHostKey,
		AcceptNewHostKeys:       config.AcceptNewHostKeys,
		IdentityFiles:           config.IdentityFiles,
		AdditionalIdentityFiles: config.AdditionalIdentityFiles,
		Agent:                   config.Agent,
		AgentAddress:            config.AgentAddress,
		DialTimeout:             config.DialTimeout,
		KeepAlive:               config.KeepAlive,
		InteractiveOnly:         config.InteractiveOnly,
		InteractiveSFTP:         config.InteractiveSFTP,
		DeviceConsole:           config.DeviceConsole,
		PrimaryShell:            config.PrimaryShell,
		ProbesRefused:           config.ProbesRefused,
		NoProbes:                config.NoProbes,
		Auxiliary:               config.Auxiliary,
		Algorithms:              config.Algorithms,
	}
	for endpoint, authentication := range config.Authentication {
		wire.Authentication = append(wire.Authentication, AuthEntry{Endpoint: endpoint, Authentication: authentication})
	}
	for endpoint, relay := range config.Relays {
		wire.Relays = append(wire.Relays, RelayEntry{Endpoint: endpoint, Relay: relay})
	}
	for endpoint, keepAlive := range config.EndpointKeepAlive {
		wire.EndpointKeepAlive = append(wire.EndpointKeepAlive, KeepAliveEntry{Endpoint: endpoint, KeepAlive: keepAlive})
	}
	for endpoint, accept := range config.EndpointAcceptNewHostKeys {
		wire.EndpointAcceptNewHostKeys = append(wire.EndpointAcceptNewHostKeys, AcceptNewEntry{Endpoint: endpoint, AcceptNew: accept})
	}
	if config.Proxy != nil {
		wire.Proxy = &Proxy{
			Kind:     config.Proxy.Kind,
			Address:  config.Proxy.Address,
			Command:  config.Proxy.Command,
			Username: config.Proxy.Username,
			Password: config.Proxy.Password,
			Bypass:   config.Proxy.Bypass,
			Err:      EncodeError(config.Proxy.Err),
		}
	}
	return wire
}

// SSHConfig rebuilds an sshconn.Config from the wire form.
func (wire Config) SSHConfig() sshconn.Config {
	config := sshconn.Config{
		Host:                    wire.Host,
		Port:                    wire.Port,
		User:                    wire.User,
		ProxyJumps:              wire.ProxyJumps,
		TrustTunnelHostKey:      wire.TrustTunnelHostKey,
		AcceptNewHostKeys:       wire.AcceptNewHostKeys,
		IdentityFiles:           wire.IdentityFiles,
		AdditionalIdentityFiles: wire.AdditionalIdentityFiles,
		Agent:                   wire.Agent,
		AgentAddress:            wire.AgentAddress,
		DialTimeout:             wire.DialTimeout,
		KeepAlive:               wire.KeepAlive,
		InteractiveOnly:         wire.InteractiveOnly,
		InteractiveSFTP:         wire.InteractiveSFTP,
		DeviceConsole:           wire.DeviceConsole,
		PrimaryShell:            wire.PrimaryShell,
		ProbesRefused:           wire.ProbesRefused,
		NoProbes:                wire.NoProbes,
		Auxiliary:               wire.Auxiliary,
		Algorithms:              wire.Algorithms,
	}
	if len(wire.Authentication) > 0 {
		config.Authentication = make(map[sshconn.Endpoint]sshconn.Authentication, len(wire.Authentication))
		for _, entry := range wire.Authentication {
			config.Authentication[entry.Endpoint] = entry.Authentication
		}
	}
	if len(wire.Relays) > 0 {
		config.Relays = make(map[sshconn.Endpoint]sshconn.Relay, len(wire.Relays))
		for _, entry := range wire.Relays {
			config.Relays[entry.Endpoint] = entry.Relay
		}
	}
	if len(wire.EndpointKeepAlive) > 0 {
		config.EndpointKeepAlive = make(map[sshconn.Endpoint]sshconn.KeepAliveConfig, len(wire.EndpointKeepAlive))
		for _, entry := range wire.EndpointKeepAlive {
			config.EndpointKeepAlive[entry.Endpoint] = entry.KeepAlive
		}
	}
	if len(wire.EndpointAcceptNewHostKeys) > 0 {
		config.EndpointAcceptNewHostKeys = make(map[sshconn.Endpoint]bool, len(wire.EndpointAcceptNewHostKeys))
		for _, entry := range wire.EndpointAcceptNewHostKeys {
			config.EndpointAcceptNewHostKeys[entry.Endpoint] = entry.AcceptNew
		}
	}
	if wire.Proxy != nil {
		config.Proxy = &sshconn.Proxy{
			Kind:     wire.Proxy.Kind,
			Address:  wire.Proxy.Address,
			Command:  wire.Proxy.Command,
			Username: wire.Proxy.Username,
			Password: wire.Proxy.Password,
			Bypass:   wire.Proxy.Bypass,
			Err:      DecodeError(wire.Proxy.Err),
		}
	}
	return config
}

// Status is sshconn.Status with errors encoded as wire errors.
type Status struct {
	Version                     uint64               `json:"version"`
	ConnectionGeneration        uint64               `json:"connection_generation"`
	Phase                       sshconn.Phase        `json:"phase"`
	Endpoint                    sshconn.Endpoint     `json:"endpoint"`
	EndpointRole                sshconn.EndpointRole `json:"endpoint_role"`
	Attempt                     int                  `json:"attempt,omitempty"`
	Round                       int                  `json:"round,omitempty"`
	Exchange                    int                  `json:"exchange,omitempty"`
	Prompt                      uint64               `json:"prompt,omitempty"`
	Questions                   []sshconn.Question   `json:"questions,omitempty"`
	IdentityPath                string               `json:"identity_path,omitempty"`
	HostKey                     sshconn.HostKeyInfo  `json:"host_key,omitempty"`
	Banner                      string               `json:"banner,omitempty"`
	ServerVersion               string               `json:"server_version,omitempty"`
	Method                      string               `json:"method,omitempty"`
	SecurityKey                 bool                 `json:"security_key,omitempty"`
	System                      sshconn.RemoteSystem `json:"system,omitempty"`
	SystemProvisional           bool                 `json:"system_provisional,omitempty"`
	ProbeRefused                bool                 `json:"probe_refused,omitempty"`
	ProbeRefusalEndedConnection bool                 `json:"probe_refusal_ended_connection,omitempty"`
	ProbesAnswered              bool                 `json:"probes_answered,omitempty"`
	Negotiated                  sshconn.Negotiated   `json:"negotiated,omitempty"`
	Skipped                     []string             `json:"skipped,omitempty"`
	AgentErr                    *WireError           `json:"agent_err,omitempty"`
	Err                         *WireError           `json:"err,omitempty"`
}

// StatusFromSSH converts a connection snapshot to the wire form.
func StatusFromSSH(status sshconn.Status) Status {
	return Status{
		Version:                     status.Version,
		ConnectionGeneration:        status.ConnectionGeneration,
		Phase:                       status.Phase,
		Endpoint:                    status.Endpoint,
		EndpointRole:                status.EndpointRole,
		Attempt:                     status.Attempt,
		Round:                       status.Round,
		Exchange:                    status.Exchange,
		Prompt:                      status.Prompt,
		Questions:                   status.Questions,
		IdentityPath:                status.IdentityPath,
		HostKey:                     status.HostKey,
		Banner:                      status.Banner,
		ServerVersion:               status.ServerVersion,
		Method:                      status.Method,
		SecurityKey:                 status.SecurityKey,
		System:                      status.System,
		SystemProvisional:           status.SystemProvisional,
		ProbeRefused:                status.ProbeRefused,
		ProbeRefusalEndedConnection: status.ProbeRefusalEndedConnection,
		ProbesAnswered:              status.ProbesAnswered,
		Negotiated:                  status.Negotiated,
		Skipped:                     status.Skipped,
		AgentErr:                    EncodeError(status.AgentErr),
		Err:                         EncodeError(status.Err),
	}
}

// SSHStatus restores a connection snapshot from the wire.
func (wire Status) SSHStatus() sshconn.Status {
	return sshconn.Status{
		Version:                     wire.Version,
		ConnectionGeneration:        wire.ConnectionGeneration,
		Phase:                       wire.Phase,
		Endpoint:                    wire.Endpoint,
		EndpointRole:                wire.EndpointRole,
		Attempt:                     wire.Attempt,
		Round:                       wire.Round,
		Exchange:                    wire.Exchange,
		Prompt:                      wire.Prompt,
		Questions:                   wire.Questions,
		IdentityPath:                wire.IdentityPath,
		HostKey:                     wire.HostKey,
		Banner:                      wire.Banner,
		ServerVersion:               wire.ServerVersion,
		Method:                      wire.Method,
		SecurityKey:                 wire.SecurityKey,
		System:                      wire.System,
		SystemProvisional:           wire.SystemProvisional,
		ProbeRefused:                wire.ProbeRefused,
		ProbeRefusalEndedConnection: wire.ProbeRefusalEndedConnection,
		ProbesAnswered:              wire.ProbesAnswered,
		Negotiated:                  wire.Negotiated,
		Skipped:                     wire.Skipped,
		AgentErr:                    DecodeError(wire.AgentErr),
		Err:                         DecodeError(wire.Err),
	}
}

// ShellConfig is the serializable part of sshconn.ShellConfig.
type ShellConfig struct {
	Cols             int               `json:"cols"`
	Rows             int               `json:"rows"`
	PixelWidth       int               `json:"pixel_width,omitempty"`
	PixelHeight      int               `json:"pixel_height,omitempty"`
	SetEnv           map[string]string `json:"set_env,omitempty"`
	Term             string            `json:"term,omitempty"`
	Command          string            `json:"command,omitempty"`
	Sudo             bool              `json:"sudo,omitempty"`
	SudoPassword     string            `json:"sudo_password,omitempty"`
	IntegrateShell   bool              `json:"integrate_shell,omitempty"`
	IntegrationToken string            `json:"integration_token,omitempty"`
	StartDirectory   string            `json:"start_directory,omitempty"`
	AgentForward     bool              `json:"agent_forward,omitempty"`
	SkipUTF8Locale   bool              `json:"skip_utf8_locale,omitempty"`
	Erase            byte              `json:"erase,omitempty"`
}

// ShellConfigFromSSH copies a shell request for the wire.
func ShellConfigFromSSH(config sshconn.ShellConfig) ShellConfig {
	return ShellConfig{
		Cols:             config.Cols,
		Rows:             config.Rows,
		PixelWidth:       config.PixelWidth,
		PixelHeight:      config.PixelHeight,
		SetEnv:           config.SetEnv,
		Term:             config.Term,
		Command:          config.Command,
		Sudo:             config.Sudo,
		SudoPassword:     config.SudoPassword,
		IntegrateShell:   config.IntegrateShell,
		IntegrationToken: config.IntegrationToken,
		StartDirectory:   config.StartDirectory,
		AgentForward:     config.AgentForward,
		SkipUTF8Locale:   config.SkipUTF8Locale,
		Erase:            config.Erase,
	}
}

// SSHShellConfig rebuilds an sshconn.ShellConfig.
func (wire ShellConfig) SSHShellConfig() sshconn.ShellConfig {
	return sshconn.ShellConfig{
		Cols:             wire.Cols,
		Rows:             wire.Rows,
		PixelWidth:       wire.PixelWidth,
		PixelHeight:      wire.PixelHeight,
		SetEnv:           wire.SetEnv,
		Term:             wire.Term,
		Command:          wire.Command,
		Sudo:             wire.Sudo,
		SudoPassword:     wire.SudoPassword,
		IntegrateShell:   wire.IntegrateShell,
		IntegrationToken: wire.IntegrationToken,
		StartDirectory:   wire.StartDirectory,
		AgentForward:     wire.AgentForward,
		SkipUTF8Locale:   wire.SkipUTF8Locale,
		Erase:            wire.Erase,
	}
}

// FileStat is the numeric owner/time metadata workbench reads from
// FileInfo.Sys().(*sftp.FileStat).
type FileStat struct {
	Size  uint64 `json:"size"`
	Mode  uint32 `json:"mode"`
	Mtime uint32 `json:"mtime"`
	Atime uint32 `json:"atime"`
	UID   uint32 `json:"uid"`
	GID   uint32 `json:"gid"`
}

// FileInfo is an os.FileInfo on the wire.
type FileInfo struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	Mode    uint32    `json:"mode"`
	ModTime time.Time `json:"mod_time"`
	IsDir   bool      `json:"is_dir"`
	Stat    *FileStat `json:"stat,omitempty"`
}

// FileInfoFromOS extracts the wire metadata from an os.FileInfo.
func FileInfoFromOS(info os.FileInfo) FileInfo {
	if info == nil {
		return FileInfo{}
	}
	wire := FileInfo{
		Name:    info.Name(),
		Size:    info.Size(),
		Mode:    uint32(info.Mode()),
		ModTime: info.ModTime(),
		IsDir:   info.IsDir(),
	}
	if stat := sftpStat(info.Sys()); stat != nil {
		wire.Stat = stat
	}
	return wire
}

// Operation arguments and results. Each type is JSON-encoded into Envelope
// Args or Result.

type ConnectArgs struct {
	Config Config `json:"config"`
}

type ConnectResult struct {
	ID string `json:"id"`
}

// ActionArgs carries one connection prompt response.
type ActionArgs struct {
	Action     string   `json:"action"`
	Save       bool     `json:"save,omitempty"`
	Password   string   `json:"password,omitempty"`
	Answers    []string `json:"answers,omitempty"`
	Passphrase string   `json:"passphrase,omitempty"`
	Reusable   bool     `json:"reusable,omitempty"`
}

type OpenShellArgs struct {
	Config ShellConfig `json:"config"`
}

type OpenShellResult struct {
	ID   uint32         `json:"id"`
	Kind shellkind.Kind `json:"kind,omitempty"`
}

type ShellResizeArgs struct {
	ID          uint32 `json:"id"`
	Cols        int    `json:"cols"`
	Rows        int    `json:"rows"`
	PixelWidth  int    `json:"pixel_width,omitempty"`
	PixelHeight int    `json:"pixel_height,omitempty"`
}

type ShellIDArgs struct {
	ID uint32 `json:"id"`
}

type OpenSftpArgs struct {
	Password string `json:"password,omitempty"`
	SCP      bool   `json:"scp,omitempty"`
}

type OpenSftpResult struct {
	ID uint32 `json:"id"`
}

type SftpOpenFileArgs struct {
	ID    uint32 `json:"id"`
	Path  string `json:"path"`
	Flags int    `json:"flags,omitempty"`
}

type SftpFileArgs struct {
	ID     uint32 `json:"id"`
	Handle uint32 `json:"handle"`
}

type SftpPathArgs struct {
	ID   uint32 `json:"id"`
	Path string `json:"path"`
}

type SftpTwoPathArgs struct {
	ID    uint32 `json:"id"`
	Path  string `json:"path"`
	Path2 string `json:"path2"`
}

type SftpModeArgs struct {
	ID   uint32 `json:"id"`
	Path string `json:"path"`
	Mode uint32 `json:"mode"`
}

type SftpChownArgs struct {
	ID   uint32 `json:"id"`
	Path string `json:"path"`
	UID  uint32 `json:"uid"`
	GID  uint32 `json:"gid"`
}

type SftpTimesArgs struct {
	ID    uint32    `json:"id"`
	Path  string    `json:"path"`
	Atime time.Time `json:"atime"`
	Mtime time.Time `json:"mtime"`
}

type SftpReadArgs struct {
	Handle uint32 `json:"handle"`
	Length int    `json:"length"`
}

type SftpWriteArgs struct {
	Handle uint32 `json:"handle"`
	Data   []byte `json:"data"`
}

type SftpReadResult struct {
	Data []byte `json:"data"`
}

type SftpSeekArgs struct {
	Handle uint32 `json:"handle"`
	Offset int64  `json:"offset"`
	Whence int    `json:"whence"`
}

type SftpSeekResult struct {
	Offset int64 `json:"offset"`
}

type SftpTruncateArgs struct {
	Handle uint32 `json:"handle"`
	Size   int64  `json:"size"`
}

type SftpCountResult struct {
	Count int `json:"count"`
}

type RunCommandResult struct {
	Output []byte `json:"output,omitempty"`
}

type SftpPathResult struct {
	Path string `json:"path"`
}

type SftpInfoResult struct {
	Info *FileInfo `json:"info,omitempty"`
}

type SftpListResult struct {
	Entries []FileInfo `json:"entries"`
}

type ExecArgs struct {
	Command  string `json:"command"`
	Input    []byte `json:"input,omitempty"`
	Limit    int    `json:"limit"`
	Password string `json:"password,omitempty"`
	Sudo     bool   `json:"sudo,omitempty"`
}

type ExecResult struct {
	Output    []byte `json:"output,omitempty"`
	Stdout    []byte `json:"stdout,omitempty"`
	Stderr    []byte `json:"stderr,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	ExitCode  int    `json:"exit_code,omitempty"`
}

type StreamCommandArgs struct {
	Command       string `json:"command"`
	Input         []byte `json:"input,omitempty"`
	Password      string `json:"password,omitempty"`
	Sudo          bool   `json:"sudo,omitempty"`
	Limit         int    `json:"limit"`
	SkipLongLines bool   `json:"skip_long_lines,omitempty"`
}

type StreamOpenResult struct {
	Stream uint32 `json:"stream"`
}

type DialArgs struct {
	Network string `json:"network"`
	Address string `json:"address"`
	Shell   bool   `json:"shell,omitempty"`
}

type ListenArgs struct {
	Network string `json:"network"`
	Address string `json:"address"`
}

type ListenResult struct {
	Listener uint32 `json:"listener"`
	Address  string `json:"address"`
}

type ListenerIDArgs struct {
	Listener uint32 `json:"listener"`
}

type PingResult struct {
	Duration time.Duration `json:"duration"`
}

type ProbeShellResult struct {
	Path string         `json:"path,omitempty"`
	Kind shellkind.Kind `json:"kind,omitempty"`
}

type UploadIntegrationArgs struct {
	ShellPath string `json:"shell_path"`
	Token     string `json:"token"`
	Directory string `json:"directory,omitempty"`
	Script    string `json:"script,omitempty"`
}

type IntegrationLineResult struct {
	Line string `json:"line"`
}

type PtyIntegrationArgs struct {
	Token     string `json:"token"`
	Directory string `json:"directory,omitempty"`
}

type PtyIntegrationResult struct {
	Line string `json:"line,omitempty"`
	OK   bool   `json:"ok,omitempty"`
}

type ProbeUserShellArgs struct {
	User string `json:"user"`
}

type ProbeUserShellResult struct {
	Path string `json:"path,omitempty"`
}

type DebugTraceResult struct {
	Trace []string `json:"trace,omitempty"`
}

type ShareResult struct {
	Token string `json:"token"`
}

type AttachShareArgs struct {
	Token string `json:"token"`
}

type StreamDoneEvent struct {
	Stream uint32     `json:"stream"`
	Error  *WireError `json:"error,omitempty"`
}

type AcceptEvent struct {
	Listener uint32 `json:"listener"`
	Stream   uint32 `json:"stream"`
}

type ShellExitEvent struct {
	ID    uint32     `json:"id"`
	Error *WireError `json:"error,omitempty"`
}

// Stream event names.
const (
	EventStatus     = "status"
	EventShellExit  = "shell_exit"
	EventStreamDone = "stream_done"
	EventAccept     = "accept"
)

// Stream control operations from client to server.
const (
	OpStreamClose  = "stream_close"
	OpStreamCancel = "stream_cancel"
)

// sftpStat extracts the numeric owner and time fields from an os.FileInfo
// produced by pkg/sftp. Other platforms' Sys values are not needed by the
// browser's file panel.
func sftpStat(sys any) *FileStat {
	stat, ok := sys.(*sftp.FileStat)
	if !ok || stat == nil {
		return nil
	}
	return &FileStat{
		Size:  stat.Size,
		Mode:  stat.Mode,
		Mtime: stat.Mtime,
		Atime: stat.Atime,
		UID:   stat.UID,
		GID:   stat.GID,
	}
}
