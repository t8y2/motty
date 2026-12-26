# KVM over SSH

The workbench owns the connection, UI and timeout. This package lists guests,
reads persistent definitions, applies validated changes and requests power
operations. Only an explicit confirmation may call Save or Power. Nothing
here starts a second SSH connection or elevates privileges.

The libvirt adapter uses UUIDs and the default virsh URI of the SSH account.
The Proxmox adapter uses local VMIDs, qm and the node's pvesh API. A successful
power command acknowledges a request, not a transition to a particular state.
Do not log remote output, configuration XML, notes or stdin.

See [KVM management](../../docs/kvm-management.md) for limits and manual checks.
