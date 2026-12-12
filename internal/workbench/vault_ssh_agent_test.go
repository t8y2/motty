package workbench

import (
	"context"
	"errors"
	"net"
	"runtime"
	"testing"

	"motty/internal/sshagent"
)

func TestVaultSSHAgentIsOffByDefaultAndCanBeEnabledForTheRun(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if state.vaultSSHAgentEnabled || state.vaultSSHAgent != nil {
		t.Fatal("vault SSH agent must start disabled")
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsSecurity)
	state.Click(hitVaultSSHAgentToggle)
	if !state.vaultSSHAgentEnabled {
		t.Fatal("vault SSH agent did not enable")
	}
	if state.vaultSSHAgent == nil {
		t.Fatal("enabling the vault SSH agent did not start its service")
	}
	address := state.vaultSSHAgent.Address()
	if address == "" {
		t.Fatal("enabled vault SSH agent has no address")
	}
	state.Click(hitVaultSSHAgentToggle)
	if state.vaultSSHAgentEnabled || state.vaultSSHAgent != nil {
		t.Fatal("vault SSH agent did not stop when disabled")
	}
}

func TestVaultSSHAgentConfirmationCancelRejectsSignature(t *testing.T) {
	state := newTestState(t, testOptions(t))
	request := sshAgentSignRequest{
		ctx:      context.Background(),
		identity: sshagent.Identity{Comment: "deploy key"},
		result:   make(chan sshAgentSignResult, 1),
	}
	state.vaultSSHAgentPending = &request
	state.openVaultSSHAgentConfirmation(request)
	if state.modal != modalForm {
		t.Fatal("signature request did not open a confirmation dialog")
	}
	state.Click(hitFormCancel)
	if state.modal != modalNone {
		t.Fatal("confirmation dialog remained open after cancellation")
	}
	if result := <-request.result; !errors.Is(result.err, sshagent.ErrApprovalDenied) {
		t.Fatalf("cancel result error = %v, want approval denied", result.err)
	}
}

func TestVaultSSHAgentStopsWhenWorkbenchCloses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this test dials a Unix socket")
	}
	state := newTestState(t, testOptions(t))
	if !state.startVaultSSHAgent() {
		t.Fatal("vault SSH agent failed to start")
	}
	address := state.vaultSSHAgent.Address()
	state.Close()
	if state.vaultSSHAgent != nil || state.vaultSSHAgentEnabled {
		t.Fatal("vault SSH agent remained enabled after close")
	}
	if _, err := net.Dial("unix", address); err == nil {
		t.Fatal("vault SSH agent still accepts connections after workbench close")
	}
}
