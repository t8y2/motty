//go:build !js

package workbench

import (
	"context"
	"net"
	"strconv"

	"motty/internal/desktop"
	"motty/internal/desktop/rdp"
	spicebackend "motty/internal/desktop/spice"
	"motty/internal/desktop/vnc"
	"motty/internal/sshconn"
)

// openDesktopSession is the production opener.
func openDesktopSession(ctx context.Context, request desktopRequest) (desktop.Session, error) {
	host := request.Host
	address := net.JoinHostPort(host.Address, strconv.Itoa(int(host.Port)))
	// The account a proxy command's %r names: the user alone, without an RDP domain.
	proxyUser, _ := rdpAccount(host.User)
	keepAlive := desktopKeepAliveConfig(request.KeepAlive)
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if request.Tunnel != nil {
			if request.TunnelRelay != "" {
				return request.Tunnel.DialShellContext(ctx, request.TunnelRelay, address)
			}
			return request.Tunnel.DialContext(ctx, network, address)
		}
		var socket net.Conn
		var err error
		viaProxy := request.Proxy.Uses(address)
		if request.Direct != nil {
			// The host's network reaches through wherever Direct says; a
			// transport proxy configured for this computer has nothing to add
			// to that path.
			socket, err = request.Direct(ctx, network, address)
		} else if viaProxy {
			socket, err = request.Proxy.DialAs(ctx, request.Timeout, address, proxyUser)
		} else {
			dialer := net.Dialer{Timeout: request.Timeout, KeepAlive: -1}
			socket, err = dialer.DialContext(ctx, network, address)
		}
		if err == nil && keepAlive.Interval > 0 {
			sshconn.ConfigureTCPKeepAlive(socket, keepAlive)
		}
		return socket, err
	}
	if request.Tunnel != nil && !request.TunnelTarget {
		address = net.JoinHostPort("127.0.0.1", strconv.Itoa(int(host.Port)))
	}
	options := desktop.Options{
		// The channel follows the host's sharing switch; which window offers
		// and takes clipboard content is decided by keyboard ownership.
		AskPassword: request.Ask, AskAccountPassword: request.AskAccount, Notify: request.Notify, Clipboard: host.Clipboard && !host.desktopReadOnly(), Encrypted: request.Tunnel != nil,
		ColorDepth: host.ColorDepth, Encoding: host.PreferredEncoding, LockKeys: request.LockKeys,
		ShowLocalPointer: host.Protocol == protocolVNC && host.ShowLocalPointer,
	}
	if request.pve != nil {
		return openProxmoxDesktop(ctx, request.pve, options)
	}
	if host.Protocol == protocolRDP {
		options.DirectTCP = request.Tunnel == nil && request.Direct == nil && !request.Proxy.Uses(address)
		options.Username, options.Domain = rdpAccount(host.User)
		options.Audio = !host.NoAudio && desktopAudioOutputAvailable() // silent only when the host asked for it
		options.Microphone = host.Microphone && desktopMicrophoneAvailable()
		if folder, ok := sharedFolderOf(host); ok {
			options.SharedFolders = append(options.SharedFolders, folder)
		}
		options.Console = host.Console
		options.AlternateShell = host.AlternateShell
		options.TimeZone = systemTimeZone
		options.StandardSecurity = host.StandardSecurity
		options.AllowStandardSecurity = host.StandardFallback
		options.TLSOnly = host.TLSOnly
		options.LegacyTLS = host.LegacyTLS
		options.RawNTLM = host.RawNTLM
		options.NoH264 = host.NoH264
		effects := host.desktopEffects()
		options.Effects = &effects
		options.DeferClipboardFiles = true
		options.Width, options.Height, options.Scale = request.Width, request.Height, request.Scale
		if request.Verify != nil {
			typedAddress := net.JoinHostPort(host.Address, strconv.Itoa(int(host.Port)))
			options.VerifyCertificate = func(_ string, der []byte) error { return request.Verify(typedAddress, der) }
		}
		// The certificate is pinned under the name the user typed, not the
		// loopback address a tunneled connection dials.
		session, err := rdp.Open(ctx, dial, address, options)
		if err != nil {
			return nil, err
		}
		return session, nil
	}
	if !request.ViaSSH {
		options.Username = host.User
	}
	options.AskCredentials = request.AskCredentials
	if request.VerifyServerKey != nil {
		typedAddress := net.JoinHostPort(host.Address, strconv.Itoa(int(host.Port)))
		options.VerifyServerKey = func(_ string, publicKeyDER []byte) error {
			return request.VerifyServerKey(typedAddress, publicKeyDER)
		}
	}
	if host.Protocol == protocolSPICE {
		options.TLS = host.SpiceTLS
		if request.Verify != nil {
			typedAddress := net.JoinHostPort(host.Address, strconv.Itoa(int(host.Port)))
			options.VerifyCertificate = func(_ string, der []byte) error { return request.Verify(typedAddress, der) }
		}
		session, err := spicebackend.Open(ctx, dial, address, options)
		if err != nil {
			return nil, err
		}
		return session, nil
	}
	session, err := vnc.Open(ctx, dial, address, options)
	if err != nil {
		return nil, err // not the typed nil a Session would hold
	}
	return session, nil
}
