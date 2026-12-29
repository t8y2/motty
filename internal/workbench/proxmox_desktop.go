//go:build !js

package workbench

import (
	"context"

	"motty/internal/desktop"
	"motty/internal/desktop/spice"
	"motty/internal/desktop/vnc"
)

func openProxmoxDesktop(ctx context.Context, p *proxmoxDesktop, opts desktop.Options) (desktop.Session, error) {
	if p.err != nil {
		return nil, p.err
	}
	c, err := p.client.Console(ctx, p.target.id, p.target.mode)
	if err != nil {
		return nil, err
	}
	opts.Password = c.Password
	opts.AskPassword = nil
	opts.AskCredentials = nil
	opts.Encrypted = true
	opts.VerifyCertificate = c.Verify
	opts.TLS = c.Protocol == "spice"
	if opts.TLS {
		session, err := spice.Open(ctx, c.Dial, c.Address, opts)
		if err != nil {
			return nil, err
		}
		return session, nil
	}
	session, err := vnc.Open(ctx, c.Dial, c.Address, opts)
	if err != nil {
		return nil, err
	}
	return session, nil
}
