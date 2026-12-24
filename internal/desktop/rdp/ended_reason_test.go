package rdp

import (
	"errors"
	"fmt"
	"testing"

	rdpcore "motty/internal/rdpcore"
	"motty/internal/rdpcore/protocol/rdstls"
)

// A running session that a redirection ends on the refusal of the password the
// user gave its account ends as ErrAuthFailed, so it is not redialed. Any
// other ending is as it was: a refused password of the user's own may have
// carried a one-time code since expired, and a refused cookie is the broker's
// to send again, so a redial may get past either.
func TestARunningSessionEndedByARefusedAnswerIsAnAuthFailure(t *testing.T) {
	answer := &rdpcore.RedirectedAccountError{Domain: "CORP", Username: "bob", Err: errors.New("refused")}
	if err := endedReason(answer); !errors.Is(err, ErrAuthFailed) || !errors.Is(err, rdpcore.ErrRedirectedAccountRefused) {
		t.Fatalf("endedReason(%v) = %v, want ErrAuthFailed", answer, err)
	}
	for _, ended := range []error{
		fmt.Errorf("%w: refused", rdpcore.ErrAuthFailed),
		fmt.Errorf("%w: RDSTLS: %w", rdpcore.ErrAuthFailed, rdstls.ErrRefused),
		errors.New("connection reset"),
	} {
		if err := endedReason(ended); err != ended {
			t.Fatalf("endedReason(%v) = %v, want it unchanged", ended, err)
		}
	}
	if endedReason(nil) != nil {
		t.Fatal("a closed session has an ending")
	}
}
