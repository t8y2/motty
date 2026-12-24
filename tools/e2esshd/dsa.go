package main

import (
	"crypto/dsa"
	"crypto/rand"
	"crypto/sha1"
	"io"
	"math/big"

	"golang.org/x/crypto/ssh"
)

// dsaHostSigner is the server's DSA identity, enabled by
// E2ESSHD_DSA_HOST_KEY=1. Its public key type is ssh-dss, so the fixture
// offers exactly that host key algorithm like the old devices the
// compatibility path exists for.
type dsaHostSigner struct {
	key *dsa.PrivateKey
	pub ssh.PublicKey
}

func newDSAHostSigner() (*dsaHostSigner, error) {
	var params dsa.Parameters
	if err := dsa.GenerateParameters(&params, rand.Reader, dsa.L1024N160); err != nil {
		return nil, err
	}
	key := &dsa.PrivateKey{PublicKey: dsa.PublicKey{Parameters: params}}
	if err := dsa.GenerateKey(key, rand.Reader); err != nil {
		return nil, err
	}
	blob := ssh.Marshal(struct {
		Name       string
		P, Q, G, Y *big.Int
	}{ssh.InsecureKeyAlgoDSA, key.P, key.Q, key.G, key.Y})
	pub, err := ssh.ParsePublicKey(blob)
	if err != nil {
		return nil, err
	}
	return &dsaHostSigner{key: key, pub: pub}, nil
}

func (s *dsaHostSigner) PublicKey() ssh.PublicKey { return s.pub }

func (s *dsaHostSigner) Sign(r io.Reader, data []byte) (*ssh.Signature, error) {
	digest := sha1.Sum(data)
	rv, sv, err := dsa.Sign(r, s.key, digest[:])
	if err != nil {
		return nil, err
	}
	blob := make([]byte, 40)
	rv.FillBytes(blob[:20])
	sv.FillBytes(blob[20:])
	return &ssh.Signature{Format: ssh.InsecureKeyAlgoDSA, Blob: blob}, nil
}
