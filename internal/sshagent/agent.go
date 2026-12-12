package sshagent

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

var ErrApprovalDenied = errors.New("signature request was not approved")

type Identity struct {
	PublicKey   ssh.PublicKey
	Comment     string
	Reference   string
	Stored      bool
	Encrypted   bool
	Certificate *ssh.Certificate
}

type ListIdentities func(context.Context) ([]Identity, error)
type SignIdentity func(context.Context, Identity, []byte, agent.SignatureFlags) (*ssh.Signature, error)

type Broker struct {
	list   ListIdentities
	sign   SignIdentity
	ctx    context.Context
	cancel context.CancelFunc
}

func NewBroker(list ListIdentities, sign SignIdentity) *Broker {
	ctx, cancel := context.WithCancel(context.Background())
	return &Broker{list: list, sign: sign, ctx: ctx, cancel: cancel}
}

func (broker *Broker) Context() context.Context { return broker.ctx }

func (broker *Broker) Close() {
	broker.cancel()
}

func (broker *Broker) List() ([]*agent.Key, error) {
	if broker.list == nil {
		return nil, errors.New("identity source is unavailable")
	}
	if broker.ctx.Err() != nil {
		return nil, ErrApprovalDenied
	}
	identities, err := broker.list(broker.ctx)
	if err != nil {
		return nil, err
	}
	keys := make([]*agent.Key, 0, len(identities))
	for _, identity := range identities {
		publicKey := identity.PublicKey
		if identity.Certificate != nil {
			publicKey = identity.Certificate
		}
		if publicKey == nil {
			continue
		}
		keys = append(keys, &agent.Key{
			Format:  publicKey.Type(),
			Blob:    publicKey.Marshal(),
			Comment: identity.Comment,
		})
	}
	return keys, nil
}

func (broker *Broker) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	return broker.SignWithFlags(key, data, 0)
}

func (broker *Broker) SignWithFlags(key ssh.PublicKey, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	if err := broker.ctx.Err(); err != nil {
		return nil, ErrApprovalDenied
	}
	if key == nil || broker.list == nil || broker.sign == nil {
		return nil, ErrApprovalDenied
	}
	identities, err := broker.list(broker.ctx)
	if err != nil {
		return nil, err
	}
	var match *Identity
	for index := range identities {
		publicKey := identities[index].PublicKey
		if identities[index].Certificate != nil {
			publicKey = identities[index].Certificate
		}
		if publicKey != nil && bytes.Equal(key.Marshal(), publicKey.Marshal()) {
			identity := identities[index]
			match = &identity
			break
		}
	}
	if match == nil {
		return nil, errors.New("requested identity is not available")
	}
	signature, err := broker.sign(broker.ctx, *match, append([]byte(nil), data...), flags)
	if broker.ctx.Err() != nil {
		return nil, ErrApprovalDenied
	}
	if err != nil {
		return nil, fmt.Errorf("sign with vault identity: %w", err)
	}
	if signature == nil {
		return nil, errors.New("signer returned no signature")
	}
	return signature, nil
}

func (*Broker) Add(agent.AddedKey) error   { return errors.New("adding identities is not supported") }
func (*Broker) Remove(ssh.PublicKey) error { return errors.New("removing identities is not supported") }
func (*Broker) RemoveAll() error           { return errors.New("removing identities is not supported") }
func (*Broker) Lock([]byte) error          { return errors.New("locking the agent is not supported") }
func (*Broker) Unlock([]byte) error        { return errors.New("unlocking the agent is not supported") }
func (broker *Broker) Signers() ([]ssh.Signer, error) {
	return nil, errors.New("exporting signers is not supported")
}
func (*Broker) Extension(string, []byte) ([]byte, error) { return nil, agent.ErrExtensionUnsupported }

var _ agent.ExtendedAgent = (*Broker)(nil)
