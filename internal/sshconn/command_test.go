package sshconn

import (
	"errors"
	"fmt"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestClassifyCommandSessionErrorKeepsChannelRefusal(t *testing.T) {
	openErr := &ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "open failed"}
	err := classifyCommandSessionError(openErr)
	if !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("classifyCommandSessionError = %v, want ErrCommandRefused", err)
	}
	if !IsChannelRefused(err) {
		t.Fatalf("IsChannelRefused(%v) = false, want the wrapped OpenChannelError", err)
	}
}

func TestClassifyCommandStartErrorIsNotChannelRefusal(t *testing.T) {
	err := classifyCommandStartError("uname", fmt.Errorf("ssh: command uname failed"))
	if !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("classifyCommandStartError = %v, want ErrCommandRefused", err)
	}
	if IsChannelRefused(err) {
		t.Fatalf("IsChannelRefused(%v) = true, want an exec-request refusal left unclassified as a channel refusal", err)
	}
}
