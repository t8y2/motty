package workbench

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"motty/internal/sshagent"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

type sshAgentRequestKind uint8

const (
	sshAgentList sshAgentRequestKind = iota
	sshAgentSign
)

type sshAgentSignRequest struct {
	ctx        context.Context
	kind       sshAgentRequestKind
	identity   sshagent.Identity
	data       []byte
	flags      agent.SignatureFlags
	result     chan sshAgentSignResult
	listResult chan sshAgentListResult
}

type sshAgentListResult struct {
	identities []sshagent.Identity
	err        error
}

type sshAgentSignResult struct {
	signature *ssh.Signature
	err       error
}

func (state *State) startVaultSSHAgent() bool {
	if state.vaultSSHAgent != nil {
		return true
	}
	requests := make(chan sshAgentSignRequest, 32)
	state.vaultSSHAgentRequests = requests
	broker := sshagent.NewBroker(
		func(ctx context.Context) ([]sshagent.Identity, error) { return state.vaultSSHAgentList(requests, ctx) },
		func(ctx context.Context, identity sshagent.Identity, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
			return state.vaultSSHAgentSign(requests, ctx, identity, data, flags)
		},
	)
	service, err := sshagent.Start(broker)
	if err != nil {
		state.status = fmt.Sprintf(state.messages.VaultSSHAgentStartFailedFmt, err)
		state.vaultSSHAgentRequests = nil
		return false
	}
	state.vaultSSHAgentBroker, state.vaultSSHAgent = broker, service
	return true
}

func (state *State) stopVaultSSHAgent() {
	if state.vaultSSHAgentPending != nil {
		state.rejectVaultSSHAgentRequest()
	}
	if state.vaultSSHAgentBroker != nil {
		state.vaultSSHAgentBroker.Close()
	}
	if state.vaultSSHAgent != nil {
		_ = state.vaultSSHAgent.Close()
	}
	state.vaultSSHAgent, state.vaultSSHAgentBroker = nil, nil
	state.vaultSSHAgentRequests = nil
	state.vaultSSHAgentPending = nil
	if state.vaultSSHAgentShellCancel != nil {
		state.vaultSSHAgentShellCancel()
		state.vaultSSHAgentShellCancel = nil
	}
	state.vaultSSHAgentShellCheck++
	state.vaultSSHAgentShellRunning = false
	state.vaultSSHAgentShellTestIndex = -1
	state.vaultSSHAgentShells = nil
}

func (state *State) toggleVaultSSHAgent() bool {
	if state.vaultSSHAgentEnabled {
		state.vaultSSHAgentEnabled = false
		state.stopVaultSSHAgent()
		return true
	}
	if state.startVaultSSHAgent() {
		state.vaultSSHAgentEnabled = true
		state.vaultSSHAgentChoices()
		state.refreshVaultSSHAgentShellCommands()
	}
	return true
}

func (state *State) vaultSSHAgentList(requests chan sshAgentSignRequest, ctx context.Context) ([]sshagent.Identity, error) {
	if state.callbacksClosed.Load() {
		return nil, errors.New("workbench is closed")
	}
	result := make(chan sshAgentListResult, 1)
	request := sshAgentSignRequest{ctx: ctx, kind: sshAgentList, listResult: result}
	select {
	case requests <- request:
	case <-ctx.Done():
		return nil, errors.New("vault identity request canceled")
	case <-time.After(5 * time.Second):
		return nil, errors.New("vault identity request timed out")
	}
	state.postWake()
	select {
	case response := <-result:
		return response.identities, response.err
	case <-ctx.Done():
		return nil, errors.New("vault identity request canceled")
	case <-time.After(10 * time.Second):
		return nil, errors.New("vault identity request timed out")
	}
}

func (state *State) vaultSSHAgentListOnWindow() ([]sshagent.Identity, error) {
	if state.appAccessBlocked() {
		return nil, nil
	}
	if state.callbacksClosed.Load() {
		return nil, errors.New("workbench is closed")
	}
	identities := make([]sshagent.Identity, 0, len(state.identities))
	vaultFile := state.secrets.vault
	if vaultFile == nil || vaultFile.NeedsConversion() {
		return nil, vault.ErrNeedsConversion
	}
	for _, identity := range state.identities {
		if !identity.Stored || identity.Error != "" || identity.SecurityKey {
			continue
		}
		var passphrase []byte
		if identity.Encrypted {
			value, found, err := vaultFile.Get(passphraseSecretName(identity.Path))
			if err != nil || !found {
				continue
			}
			passphrase = []byte(value)
		}
		signer, err := loadIdentitySigner(identity, vaultFile, passphrase)
		clear(passphrase)
		if err != nil {
			continue
		}
		entry := sshagent.Identity{
			PublicKey: signer.PublicKey(), Comment: identity.Name,
			Reference: identity.Path, Stored: identity.Stored, Encrypted: identity.Encrypted,
		}
		if identity.Certificate {
			var certificate *ssh.Certificate
			if identity.Stored {
				data, err := storedCertificateReader(vaultFile)(identity.Path)
				if err != nil {
					continue
				}
				certificate, err = sshconn.CertificateFor(data, signer.PublicKey())
				if err != nil {
					continue
				}
			} else {
				certificate, err = sshconn.ReadCertificate(identity.Path+"-cert.pub", signer.PublicKey())
				if err != nil {
					continue
				}
			}
			entry.Certificate = certificate
			entry.Comment = certificate.KeyId
		}
		identities = append(identities, entry)
	}
	return identities, nil
}

func (state *State) vaultSSHAgentSign(requests chan sshAgentSignRequest, ctx context.Context, identity sshagent.Identity, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	if state.callbacksClosed.Load() {
		return nil, errors.New("workbench is closed")
	}
	requestContext, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	request := sshAgentSignRequest{ctx: requestContext, kind: sshAgentSign, identity: identity, data: append([]byte(nil), data...), flags: flags, result: make(chan sshAgentSignResult, 1)}
	select {
	case requests <- request:
	case <-ctx.Done():
		return nil, errors.New("signature request canceled")
	case <-time.After(5 * time.Second):
		return nil, errors.New("signature request timed out")
	}
	state.postWake()
	select {
	case result := <-request.result:
		return result.signature, result.err
	case <-requestContext.Done():
		return nil, errors.New("signature request canceled")
	}
}

func (state *State) pumpVaultSSHAgentRequests() {
	if state.vaultSSHAgentRequests == nil {
		return
	}
	if pending := state.vaultSSHAgentPending; pending != nil {
		if pending.ctx.Err() != nil {
			state.rejectVaultSSHAgentRequest()
			if state.modal == modalForm && state.form.title == state.messages.VaultSSHAgentConfirmTitle {
				state.closeModal()
			}
		}
		return
	}
	select {
	case request := <-state.vaultSSHAgentRequests:
		if request.ctx != nil && request.ctx.Err() != nil {
			return
		}
		if request.kind == sshAgentList {
			identities, err := state.vaultSSHAgentListOnWindow()
			request.listResult <- sshAgentListResult{identities: identities, err: err}
			return
		}
		if request.ctx.Err() != nil {
			return
		}
		if state.appAccessBlocked() {
			request.result <- sshAgentSignResult{err: errors.New("workbench is locked")}
			return
		}
		state.vaultSSHAgentPending = &request
		context.AfterFunc(request.ctx, state.postWake)
		state.openVaultSSHAgentConfirmation(request)
	default:
	}
}

func (state *State) openVaultSSHAgentConfirmation(request sshAgentSignRequest) {
	if state.modal != modalNone {
		state.vaultSSHAgentPending = nil
		request.result <- sshAgentSignResult{err: sshagent.ErrApprovalDenied}
		return
	}
	m := state.messages
	state.openForm(formDialog{
		title:       m.VaultSSHAgentConfirmTitle,
		description: fmt.Sprintf(m.VaultSSHAgentConfirmFmt, request.identity.Comment),
		submit:      m.VaultSSHAgentAllow,
		run: func(state *State, _ *formDialog) string {
			pending := state.vaultSSHAgentPending
			state.vaultSSHAgentPending = nil
			state.closeModal()
			if pending != nil {
				state.signVaultSSHAgentRequest(*pending)
			}
			return ""
		},
		cancel: func(state *State) { state.rejectVaultSSHAgentRequest() },
	})
}

func (state *State) rejectVaultSSHAgentRequest() {
	request := state.vaultSSHAgentPending
	state.vaultSSHAgentPending = nil
	if request != nil {
		request.result <- sshAgentSignResult{err: sshagent.ErrApprovalDenied}
	}
}

func (state *State) signVaultSSHAgentRequest(request sshAgentSignRequest) {
	if state.appAccessBlocked() {
		request.result <- sshAgentSignResult{err: errors.New("workbench is locked")}
		return
	}
	if request.ctx.Err() != nil {
		request.result <- sshAgentSignResult{err: errors.New("signature request canceled")}
		return
	}
	if state.secrets.vault == nil || state.secrets.vault.NeedsConversion() {
		request.result <- sshAgentSignResult{err: vault.ErrNeedsConversion}
		return
	}
	var selected identityRecord
	found := false
	for _, identity := range state.identities {
		if identity.Stored && identity.Path == request.identity.Reference && identity.Stored == request.identity.Stored {
			selected, found = identity, true
			break
		}
	}
	if !found || selected.Error != "" || selected.SecurityKey {
		request.result <- sshAgentSignResult{err: errors.New("identity is no longer available")}
		return
	}
	var passphrase []byte
	if selected.Encrypted {
		value, ok, err := state.secrets.vault.Get(passphraseSecretName(selected.Path))
		if err != nil || !ok {
			request.result <- sshAgentSignResult{err: errors.New("key passphrase is unavailable")}
			return
		}
		passphrase = []byte(value)
	}
	signer, err := loadIdentitySigner(selected, state.secrets.vault, passphrase)
	clear(passphrase)
	if err != nil {
		request.result <- sshAgentSignResult{err: err}
		return
	}
	if !bytes.Equal(signer.PublicKey().Marshal(), request.identity.PublicKey.Marshal()) {
		request.result <- sshAgentSignResult{err: errors.New("identity changed before signing")}
		return
	}
	if request.identity.Certificate != nil {
		signer, err = ssh.NewCertSigner(request.identity.Certificate, signer)
		if err != nil {
			request.result <- sshAgentSignResult{err: err}
			return
		}
	}
	var signature *ssh.Signature
	if request.flags != 0 {
		algorithmSigner, ok := signer.(ssh.AlgorithmSigner)
		if !ok {
			request.result <- sshAgentSignResult{err: errors.New("key does not support requested signature algorithm")}
			return
		}
		algorithm := ""
		switch request.flags {
		case agent.SignatureFlagRsaSha256:
			algorithm = ssh.KeyAlgoRSASHA256
		case agent.SignatureFlagRsaSha512:
			algorithm = ssh.KeyAlgoRSASHA512
		default:
			request.result <- sshAgentSignResult{err: errors.New("unsupported signature algorithm")}
			return
		}
		signature, err = algorithmSigner.SignWithAlgorithm(rand.Reader, request.data, algorithm)
	} else {
		signature, err = signer.Sign(rand.Reader, request.data)
	}
	request.result <- sshAgentSignResult{signature: signature, err: err}
}
