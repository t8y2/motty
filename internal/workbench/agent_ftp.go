package workbench

import (
	"context"
	"errors"
	"strings"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/charset"
	"motty/internal/ftpclient"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

func (host Host) ftpProtocol() string {
	if host.FTPMode == ftpclient.TLSOff {
		return "ftp"
	}
	return "ftps"
}

func (host Host) agentTitle() string {
	if host.Protocol == protocolFTP {
		return host.Label + " [" + strings.ToUpper(host.ftpProtocol()) + ", files only]"
	}
	return host.Label
}

func (catalog *hostCatalog) permitsFTP(host Host) bool {
	current, ok := catalog.hostByCatalogID(host.CatalogID)
	return ok && host.Protocol == protocolFTP && catalog.agentHosts[host.CatalogID] && sameEndpoint(current, host) && current.Credential == host.Credential && current.Encoding == host.Encoding
}

// MCP cannot answer an interactive login. Check both the approved target
// and the current setting, including when a lazy backend opens a socket.
func (catalog *hostCatalog) interactiveFTP(host Host) bool {
	current, _ := catalog.hostByCatalogID(host.CatalogID)
	return host.PromptCredentials || current.PromptCredentials
}

// A file request owns its FTP control and data sessions. Never put them
// in the SSH connection pool or ask the desktop to unlock a password.
func (b *agentBackend) openAgentFTP(ctx context.Context, host Host) (sftpclient.Remote, error) {
	catalog := b.snapshot()
	if b.options.webToken != "" || !catalog.permitsFTP(host) {
		return nil, errAgentNoHost
	}
	if catalog.interactiveFTP(host) {
		return nil, errors.New("this FTP host requires interactive credentials for each connection")
	}
	target := host
	env, credentials, err := b.agentConnectEnv()
	if err != nil {
		return nil, err
	}
	host.User = catalog.login(host)
	var password string
	if host.User != "anonymous" {
		var found bool
		password, found, err = credentials.Get(catalog.passwordSecret(host, sshconn.Endpoint{}, sshconn.EndpointTarget))
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errors.New("save the FTP password in Motty before connecting with MCP")
		}
	}
	dial := catalog.ftpDialer(host, catalog.proxyForHost(host, env), nil)
	return sftpclient.OpenFTP(func() (sftpclient.FTPAccount, error) {
		ctx, cancel := context.WithCancel(ctx)
		account := &agentFTPAccount{backend: b, host: target, cancel: cancel}
		b.mu.Lock()
		current := b.view.Load()
		if b.closed || b.transferCtx.Err() != nil || !current.permitsFTP(target) || current.interactiveFTP(target) {
			b.mu.Unlock()
			cancel()
			return nil, errAgentNoHost
		}
		if b.ftpAccounts == nil {
			b.ftpAccounts = make(map[*agentFTPAccount]struct{})
		}
		b.ftpAccounts[account] = struct{}{}
		b.mu.Unlock()
		client, err := dial(ctx, host, password)
		if err != nil {
			account.release()
			return nil, err
		}
		// Dial observes cancellation only during login. Interrupt stalled
		// commands and data streams without waiting for the Remote lock.
		account.Client = client
		account.stop = context.AfterFunc(ctx, func() { _ = client.Close() })
		return account, nil
	}, host.Encoding), nil
}

type agentFTPAccount struct {
	*ftpclient.Client
	backend *agentBackend
	host    Host
	cancel  context.CancelFunc
	stop    func() bool
}

func (a *agentFTPAccount) release() {
	a.cancel()
	a.backend.mu.Lock()
	delete(a.backend.ftpAccounts, a)
	a.backend.mu.Unlock()
}

func (a *agentFTPAccount) Close() error {
	a.stop()
	a.release()
	return a.Client.Close()
}

// FTP tools use the same gate as other file operations. The desktop binds
// one exact saved host before approval instead of resolving a label later.
type agentFTPFiles struct {
	gate.Backend
	backend *agentBackend
	host    Host
}

func (f agentFTPFiles) open(ctx context.Context, session, path string) (sftpclient.Remote, string, error) {
	if session != f.host.CatalogID {
		return nil, "", errAgentNoHost
	}
	encoded, err := charset.EncodeFilename(path, f.host.Encoding)
	if err != nil {
		return nil, "", err
	}
	remote, err := f.backend.openAgentFTP(ctx, f.host)
	return remote, encoded, err
}

func (f agentFTPFiles) ListDir(ctx context.Context, a tools.SFTPListArgs) ([]gate.FileEntry, error) {
	remote, path, err := f.open(ctx, a.Session, a.Path)
	if err != nil {
		return nil, err
	}
	defer remote.Close()
	entries, err := listRemoteDir(remote, path)
	for i := range entries {
		entries[i].Name = charset.DecodeFilename(entries[i].Name, f.host.Encoding)
	}
	return entries, err
}

func (f agentFTPFiles) ReadFile(ctx context.Context, a tools.SFTPReadArgs) (string, bool, error) {
	remote, path, err := f.open(ctx, a.Session, a.Path)
	if err != nil {
		return "", false, err
	}
	defer remote.Close()
	return readRemoteFile(remote, path, a.MaxBytes)
}

func (f agentFTPFiles) WriteFile(ctx context.Context, a tools.SFTPWriteArgs) error {
	remote, path, err := f.open(ctx, a.Session, a.Path)
	if err != nil {
		return err
	}
	defer remote.Close()
	return sftpclient.WriteFile(remote, path, []byte(a.Content), a.Overwrite)
}

func (f agentFTPFiles) Remove(ctx context.Context, a tools.SFTPRemoveArgs) error {
	remote, path, err := f.open(ctx, a.Session, a.Path)
	if err != nil {
		return err
	}
	defer remote.Close()
	return sftpclient.Delete(remote, path)
}
