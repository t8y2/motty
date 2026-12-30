package slurm

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"time"
)

// The private CA is local and unique to this listener. Only its public
// certificate and the server's identity travel over the control channel.
func listenerTLS(boot map[string]any) (*tls.Config, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	root := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Motty temporary collector CA"},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(1, 0, 0),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, root, root, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	root, err = x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	encode := func(kind string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))
	}
	boot["client"] = encode("CERTIFICATE", der)
	const name = "collector.motty.invalid"
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: name}
	for i, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth} {
		secret, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(int64(i + 2)), Subject: pkix.Name{CommonName: name},
			NotBefore: root.NotBefore, NotAfter: root.NotAfter, DNSNames: []string{name},
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
		cert, err := x509.CreateCertificate(rand.Reader, leaf, root, &secret.PublicKey, key)
		if err != nil {
			return nil, err
		}
		if usage == x509.ExtKeyUsageServerAuth {
			priv, err := x509.MarshalPKCS8PrivateKey(secret)
			if err != nil {
				return nil, err
			}
			boot["key"] = encode("PRIVATE KEY", priv)
			boot["cert"] = encode("CERTIFICATE", cert)
		} else {
			cfg.Certificates = []tls.Certificate{{Certificate: [][]byte{cert}, PrivateKey: secret}}
		}
	}
	return cfg, nil
}
