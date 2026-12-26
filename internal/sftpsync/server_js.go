//go:build js

package sftpsync

import (
	"errors"

	"golang.org/x/crypto/ssh"
)

// ServerConfig configures an embedded SFTP sync server (unsupported in js builds).
type ServerConfig struct {
	ListenAddr     string
	HostKey        ssh.Signer
	User           string
	Password       string
	AuthorizedKeys []ssh.PublicKey
	StoragePath    string
	ValidateUpload func(data []byte) error
	OnRemoteWrite  func(data []byte, stat RemoteStat)
}

// Server is a stub on Web/WASM builds.
type Server struct{}

// StartServer is unavailable in Web/WASM builds.
func StartServer(ServerConfig) (*Server, error) {
	return nil, errors.New("sftpsync: embedded SFTP server is only available in desktop builds")
}

func (*Server) Addr() string                            { return "" }
func (*Server) Fingerprint() string                     { return "" }
func (*Server) StatInfo() (RemoteStat, bool)            { return RemoteStat{}, false }
func (*Server) CurrentData() ([]byte, RemoteStat, bool) { return nil, RemoteStat{}, false }
func (*Server) Publish([]byte) error                    { return nil }
func (*Server) PublishIfMatch(bool, int64, []byte) (bool, error) {
	return false, nil
}
func (*Server) Close() error { return nil }

func GenerateHostKey() (string, ssh.Signer, error) {
	return "", nil, errors.New("sftpsync: unavailable in js builds")
}

func ParseHostKey(string) (ssh.Signer, error) {
	return nil, errors.New("sftpsync: unavailable in js builds")
}

func ParseAuthorizedKeys(string) ([]ssh.PublicKey, error) {
	return nil, errors.New("sftpsync: unavailable in js builds")
}
