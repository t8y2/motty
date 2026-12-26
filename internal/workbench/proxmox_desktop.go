//go:build !js

package workbench

import (
	"context"
	"errors"
	"net"

	"motty/internal/desktop"
	"motty/internal/desktop/spice"
	"motty/internal/desktop/vnc"
)

func openProxmoxDesktop(ctx context.Context, p *proxmoxDesktop, opts desktop.Options) (desktop.Session, error) {
	if p.err != nil {
		return nil, p.err
	}
	mode := p.target.mode
	for {
		c, err := p.client.Console(ctx, p.target.id, mode)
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
			if err == nil {
				return session, nil
			}
			// Only an unreachable proxy warrants a second ticket. Certificate and
			// authorization failures must surface without a protocol downgrade.
			var op *net.OpError
			if mode == "auto" && ctx.Err() == nil && errors.As(err, &op) && op.Op == "dial" {
				mode = "vnc"
				continue
			}
			return nil, err
		}
		session, err := vnc.Open(ctx, c.Dial, c.Address, opts)
		if err != nil {
			return nil, err
		}
		return session, nil
	}
}
