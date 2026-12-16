package sshconn

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/crypto/ssh/agent"
)

// PuTTY derives Pageant's pipe suffix from the CryptProtectMemory-obscured
// 16-byte block holding "Pageant" (capi_obfuscate_string in
// windows/utils/cryptoapi.c). Any other block size makes CryptProtectMemory
// reject the buffer and hashes the plaintext, so the computed name never
// matches the pipe a running Pageant listens on.
func TestPageantPipeSuffixMatchesPutty(t *testing.T) {
	block := make([]byte, 16)
	copy(block, "Pageant")
	cryptProtectMemoryW.Call(uintptr(unsafe.Pointer(&block[0])), uintptr(len(block)), cryptProtectMemoryCrossProcess)
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(block)))
	hash := sha256.New()
	hash.Write(length[:])
	hash.Write(block)
	want := hex.EncodeToString(hash.Sum(nil))
	if got := pageantPipeSuffix(); got != want {
		t.Fatalf("pageantPipeSuffix = %s, want the suffix PuTTY computes, %s", got, want)
	}
}

// A Pageant pipe whose hash differs from the computed one is still reached by
// the user-scoped fallback, and the fallback returns a name that names the
// pipe in the namespace rather than repeating its "pageant." prefix.
func TestPageantFallbackFindsPipe(t *testing.T) {
	if namedPipeExists(pageantPipeName()) {
		t.Skip("a Pageant pipe at the computed name is already present")
	}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: private, Comment: "pageant-key"}); err != nil {
		t.Fatal(err)
	}
	address := pageantPipePrefix + pageantUsername() + "." + strings.Repeat("0", 64)
	listener, err := winio.ListenPipe(address, nil)
	if err != nil {
		t.Skipf("cannot create a pipe at %s: %v", address, err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer connection.Close()
				_ = agent.ServeAgent(keyring, connection)
			}()
		}
	}()

	if got := findPageantPipe(); got != address {
		t.Fatalf("findPageantPipe = %q, want %q", got, address)
	}
	if got := pageantAgentAddress(); got != address {
		t.Fatalf("pageantAgentAddress = %q, want %q", got, address)
	}
	link, err := dialAgent(address)
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	signers, err := agent.NewClient(link).Signers()
	if err != nil || len(signers) != 1 {
		t.Fatalf("Signers = %v, %v", signers, err)
	}
	data := []byte("probe")
	signature, err := signers[0].Sign(rand.Reader, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := signers[0].PublicKey().Verify(data, signature); err != nil {
		t.Fatalf("signature from the Pageant pipe did not verify: %v", err)
	}
}
