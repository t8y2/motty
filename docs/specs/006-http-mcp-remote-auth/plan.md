# HTTP MCP Remote Authentication and Diagnostics

## Status

Implemented. This document records the delivered behavior and its security
constraints.

## Goals

- Let users configure remote HTTP MCP access from Motty Settings.
- Keep desktop master-token access from non-loopback clients disabled by
  default and require explicit confirmation to enable it.
- Let users create, inspect, replace, and revoke separately scoped named HTTP
  client tokens.
- Distinguish invalid credentials, denied remote master-token use, and a valid
  named token whose desktop service is temporarily unavailable.
- Keep remote endpoint examples useful without showing or copying a credential
  that cannot authenticate at that endpoint.

## Delivered behavior

### Authentication and named clients

- `ai.mcp.allow_remote_master` is an explicit, persistent, default-off setting.
  It only changes authentication policy for a listener exposed beyond loopback;
  it does not change the listener or relax Host and Origin checks.
- Named HTTP clients have independent host scope, access limits, allowed tools,
  and optional Shell/Sudo capabilities. The desktop stores grant metadata and an
  HMAC verifier, never the plaintext token.
- A newly issued token is displayed once. Reissuing the same client name
  invalidates its previous token; revocation removes access immediately.
- HTTP status behavior distinguishes invalid or revoked credentials (401), a
  remote desktop master token rejected by policy (403), and a valid named token
  with a locked Motty instance or no open window (503).
- The CLI `--http-client`, `--revoke-http-client`, `--host`, and `--all-hosts`
  flows remain available and use the same authorization records.

### Settings and client configuration

- Settings > MCP includes the remote master-token switch, named-client
  management, one-time token controls, and a read-only connection check.
- The desktop master token is explicitly identified as a separate credential.
  Remote binds offer a direct action to create a named client token.
- A redacted MCP configuration preview remains available for a remote endpoint.
  When master-token access is disabled, the preview and copy actions use the
  `NAMED_CLIENT_TOKEN` template placeholder. When remote master-token access is
  enabled, the configuration uses the desktop master token.
- Generated configurations put exactly one `Bearer ` scheme in the
  `Authorization` header. A named token is never recoverable after its one-time
  display is closed.

### Remote endpoint selection

- A `0.0.0.0` bind continues listening on all IPv4 interfaces. The Remote access
  IP combobox selects which local interface address is advertised and used by
  remote configuration previews and copied endpoint URLs; it does not narrow
  the listener's bind.
- Candidate addresses are de-duplicated, sorted with private addresses first,
  and exclude loopback, unspecified, link-local, and multicast addresses.
- The selected address is persisted. Interface choices are cached for one
  minute, and publishing an already selected valid address does not enumerate
  interfaces again or restart the MCP server.
- A specific non-loopback bind advertises that address directly. Loopback
  listeners continue to use their local endpoint.

## Security and compatibility constraints

- Remote master-token access remains off after upgrade unless the user enables
  it and confirms the warning.
- Named-client host and tool restrictions, revocation, master-token reset
  invalidation, and per-client session isolation remain in force.
- Plain HTTP carries credentials in cleartext; the Settings page and docs advise
  using a trusted LAN, VPN/tunnel, or TLS reverse proxy.
- Diagnostics do not log Authorization headers or expose token verifiers,
  private keys, passwords, signatures, or vault contents.
- SSH Agent identity enumeration is independent of HTTP MCP authentication and
  is outside this change.

## Verification coverage

Focused tests cover default-off policy, loopback and remote master-token
behavior, named-token issue/reissue/revocation, HTTP status distinctions,
configuration templates, endpoint selection, and the Settings UI. The named
client dialog and the remote-IP combobox are painted in regression tests so
unsupported widget attributes are caught before launch.

Exact commands and results are recorded in `verification.md`.
