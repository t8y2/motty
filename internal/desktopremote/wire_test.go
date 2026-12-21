package desktopremote

import (
	"encoding/json"
	"testing"
)

func TestRequestCarriesAlternateShell(t *testing.T) {
	data, err := json.Marshal(Request{Protocol: "rdp", AlternateShell: "sso OTP:123456"})
	if err != nil {
		t.Fatal(err)
	}
	var back Request
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.AlternateShell != "sso OTP:123456" {
		t.Fatalf("alternate shell after JSON round trip = %q, want %q", back.AlternateShell, "sso OTP:123456")
	}
}
