package rdp

import (
	"errors"
	"fmt"
	"testing"

	rdpcore "motty/internal/rdpcore"
	"motty/internal/rdpcore/protocol/rdstls"
)

// A running session that a redirection ends on a refused or missing password
// ends as ErrAuthFailed, so it is not redialed; any other ending is as it was.
func TestARunningSessionEndedByARefusalIsAnAuthFailure(t *testing.T) {
	refused := fmt.Errorf("%w: refused", rdpcore.ErrAuthFailed)
	if err := endedReason(refused); !errors.Is(err, ErrAuthFailed) || !errors.Is(err, rdpcore.ErrAuthFailed) {
		t.Fatalf("endedReason(%v) = %v, want ErrAuthFailed", refused, err)
	}
	cookie := fmt.Errorf("%w: RDSTLS: %w", rdpcore.ErrAuthFailed, rdstls.ErrRefused)
	if err := endedReason(cookie); errors.Is(err, ErrAuthFailed) {
		t.Fatalf("endedReason(%v) = %v: a refused cookie is redialed for a fresh one", cookie, err)
	}
	sent := fmt.Errorf("%w: %w: refused", rdpcore.ErrAuthFailed, rdpcore.ErrRedirectPasswordRefused)
	if err := endedReason(sent); errors.Is(err, ErrAuthFailed) {
		t.Fatalf("endedReason(%v) = %v: a refused password the redirection sent is redialed", sent, err)
	}
	dropped := errors.New("connection reset")
	if err := endedReason(dropped); err != dropped {
		t.Fatalf("endedReason(%v) = %v, want it unchanged", dropped, err)
	}
	if endedReason(nil) != nil {
		t.Fatal("a closed session has an ending")
	}
}
