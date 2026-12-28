package otp

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// RFC 4226 appendix D: the key is the ASCII "12345678901234567890".
func TestHOTPMatchesRFC4226(t *testing.T) {
	secret := Secret{Kind: HOTP, Key: []byte("12345678901234567890"), Digits: 6, Algorithm: "SHA1"}
	want := []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"}
	for counter, code := range want {
		secret.Counter = uint64(counter)
		if got := secret.Code(time.Time{}); got != code {
			t.Errorf("counter %d: %s, want %s", counter, got, code)
		}
	}
}

// RFC 6238 appendix B: 8 digits, and the three hashes' own keys.
func TestTOTPMatchesRFC6238(t *testing.T) {
	keys := map[string]string{
		"SHA1":   "12345678901234567890",
		"SHA256": "12345678901234567890123456789012",
		"SHA512": "1234567890123456789012345678901234567890123456789012345678901234",
	}
	cases := []struct {
		unix      int64
		algorithm string
		code      string
	}{
		{59, "SHA1", "94287082"}, {59, "SHA256", "46119246"}, {59, "SHA512", "90693936"},
		{1111111109, "SHA1", "07081804"}, {1111111109, "SHA256", "68084774"}, {1111111109, "SHA512", "25091201"},
		{20000000000, "SHA1", "65353130"}, {20000000000, "SHA256", "77737706"}, {20000000000, "SHA512", "47863826"},
	}
	for _, test := range cases {
		secret := Secret{Kind: TOTP, Key: []byte(keys[test.algorithm]), Digits: 8, Period: 30, Algorithm: test.algorithm}
		if got := secret.Code(time.Unix(test.unix, 0)); got != test.code {
			t.Errorf("%s at %d: %s, want %s", test.algorithm, test.unix, got, test.code)
		}
	}
}

func TestParseReadsABareSeedWithBlanksAndAnyCase(t *testing.T) {
	// "12345678901234567890" in base32.
	secret, err := Parse("gezd gnbv gy3t qojq gezd gnbv gy3t qojq")
	if err != nil {
		t.Fatal(err)
	}
	if string(secret.Key) != "12345678901234567890" || secret.Kind != TOTP || secret.Digits != 6 || secret.Period != 30 {
		t.Fatalf("%+v", secret)
	}
	if code := secret.Code(time.Unix(59, 0)); code != "287082" {
		t.Fatalf("code %s", code)
	}
}

func TestParseReadsAnOtpauthAddress(t *testing.T) {
	secret, err := Parse("otpauth://totp/Example%20Co:alice@example.com?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&issuer=Example%20Co&digits=8&period=60&algorithm=sha256")
	if err != nil {
		t.Fatal(err)
	}
	if secret.Issuer != "Example Co" || secret.Account != "alice@example.com" || secret.Digits != 8 || secret.Period != 60 || secret.Algorithm != "SHA256" {
		t.Fatalf("%+v", secret)
	}
	hotp, err := Parse("otpauth://hotp/me?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&counter=5")
	if err != nil || hotp.Kind != HOTP || hotp.Counter != 5 {
		t.Fatalf("%+v, %v", hotp, err)
	}
	if hotp.Code(time.Now()) != "254676" || hotp.Next().Counter != 6 || hotp.Counter != 5 {
		t.Fatalf("code %s next %d", hotp.Code(time.Now()), hotp.Next().Counter)
	}
}

func TestParseRefusesWhatIsNotASecret(t *testing.T) {
	for name, input := range map[string]string{
		"empty": " ", "not base32": "hello world!", "too short": "GEZDGNBV", "wrong host": "otpauth://steam/x?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
		"no secret": "otpauth://totp/x", "digits": "otpauth://totp/x?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&digits=12",
		"period": "otpauth://totp/x?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&period=0", "algorithm": "otpauth://totp/x?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&algorithm=md5",
		"counter": "otpauth://hotp/x?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&counter=-1",
	} {
		if _, err := Parse(input); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestStringRoundTripsAndKeepsTheHOTPPlace(t *testing.T) {
	original, err := Parse("otpauth://hotp/Corp:bob?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&issuer=Corp&digits=7&algorithm=SHA512&counter=41")
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(original.Next().String())
	if err != nil {
		t.Fatal(err)
	}
	if again.Counter != 42 || again.Digits != 7 || again.Algorithm != "SHA512" || again.Issuer != "Corp" || again.Account != "bob" || string(again.Key) != string(original.Key) {
		t.Fatalf("%+v", again)
	}
	if strings.Contains(original.String(), "period") {
		t.Fatalf("a HOTP address carries no period: %s", original)
	}
}

func TestParseDecodesTheLabelOnce(t *testing.T) {
	secret, err := Parse("otpauth://totp/Corp:a%2541b?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ")
	if err != nil {
		t.Fatal(err)
	}
	if secret.Issuer != "Corp" || secret.Account != "a%41b" {
		t.Fatalf("issuer %q account %q", secret.Issuer, secret.Account)
	}
	again, err := Parse(secret.String())
	if err != nil {
		t.Fatal(err)
	}
	if again.Issuer != "Corp" || again.Account != "a%41b" {
		t.Fatalf("round trip: issuer %q account %q", again.Issuer, again.Account)
	}
}

func TestRemainingCountsDownWithinThePeriod(t *testing.T) {
	secret := Secret{Kind: TOTP, Period: 30}
	if got := secret.Remaining(time.Unix(59, 0)); got != time.Second {
		t.Fatalf("remaining %v", got)
	}
	if got := secret.Remaining(time.Unix(60, 0)); got != 30*time.Second {
		t.Fatalf("remaining %v", got)
	}
	if (Secret{Kind: HOTP}).Remaining(time.Now()) != 0 {
		t.Fatal("a counter has no clock")
	}
}

func TestQuestionWordingIsRecognised(t *testing.T) {
	for question, want := range map[string]bool{
		"Verification code: ": true, "Enter OTP:": true, "Authenticator code": true, "Duo passcode or option (1-3):": true,
		"请输入动态口令:": true, "请输入登录口令:": false, "Password: ": false, "Password for alice@host:": false, "": false,
		"請輸入驗證碼：": true, "請輸入一次性密碼：": true, "請輸入登入密碼：": false,
	} {
		if got := LooksLikeQuestion(question); got != want {
			t.Errorf("%q: %v", question, got)
		}
	}
}

func echoCode(code string) string {
	if runtime.GOOS == "windows" {
		if code == "" {
			return "rem"
		}
		return "echo " + code
	}
	if code == "" {
		return "true"
	}
	return "printf " + code
}

func TestParseReadsACommandSource(t *testing.T) {
	command := echoCode("123456")
	secret, err := Parse("cmd:" + command)
	if err != nil {
		t.Fatal(err)
	}
	if secret.Kind != TOTP || secret.Command != command || secret.Digits != 0 || secret.Period != 30 {
		t.Fatalf("secret = %+v", secret)
	}
	code, err := secret.CodeWithError(time.Unix(100, 0))
	if err != nil || code != "123456" {
		t.Fatalf("code = %q, err = %v", code, err)
	}
	again, err := Parse(secret.String())
	if err != nil || again.Command != command {
		t.Fatalf("round trip = %+v, %v", again, err)
	}
}

func TestCommandSourceAcceptsNonNumericAndAnyLength(t *testing.T) {
	for _, output := range []string{"123456", "12345678", "1234", "ABCD-EF", "otp-token"} {
		secret, err := Parse("cmd:" + echoCode(output))
		if err != nil {
			t.Fatal(err)
		}
		// Separate windows keep the cache from masking a failed stdout check.
		code, err := secret.CodeWithError(time.Unix(100, 0))
		if err != nil || code != output {
			t.Errorf("output %q: code = %q, err = %v", output, code, err)
		}
	}
}

func TestCommandSourceRejectsEmptyOutput(t *testing.T) {
	if _, err := Parse("cmd:   "); !errors.Is(err, ErrCommand) {
		t.Fatalf("empty command err = %v, want ErrCommand", err)
	}
	empty, err := Parse("cmd:" + echoCode(""))
	if err != nil {
		t.Fatal(err)
	}
	if code, err := empty.CodeWithError(time.Unix(200, 0)); !errors.Is(err, ErrCommandOutput) || code != "" {
		t.Fatalf("empty output = %q, err = %v; want empty code and ErrCommandOutput", code, err)
	}
}

func TestCommandSourceRunsOncePerWindow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "otp.sh")
	count := filepath.Join(dir, "count")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nn=$(cat \"$1\" 2>/dev/null || echo 0)\nn=$((n+1))\necho $n > \"$1\"\nprintf 654321\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(count, []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret, err := Parse("cmd:sh " + script + " " + count)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(300, 0)
	for i := 0; i < 2; i++ {
		if code, err := secret.CodeWithError(now); err != nil || code != "654321" {
			t.Fatalf("call %d: code = %q, err = %v", i, code, err)
		}
	}
	got, err := os.ReadFile(count)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "1" {
		t.Fatalf("command ran %s times in one window, want 1", strings.TrimSpace(string(got)))
	}
	if _, err := secret.CodeWithError(now.Add(31 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(count)
	if strings.TrimSpace(string(got)) != "2" {
		t.Fatalf("command ran %s times after the window changed, want 2", strings.TrimSpace(string(got)))
	}
}

func TestCommandSourceRejectsMultilineOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script")
	}
	secret, err := Parse("cmd:sh -c 'echo 654321; echo extra'")
	if err != nil {
		t.Fatal(err)
	}
	if code, err := secret.CodeWithError(time.Unix(400, 0)); err == nil || code != "" {
		t.Fatalf("multiline output = %q, err = %v; want rejected", code, err)
	}
}

func TestCommandTimeoutKillsChildHoldingStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell sleep")
	}
	commandTimeoutValue.Store(int64(150 * time.Millisecond))
	t.Cleanup(func() { commandTimeoutValue.Store(0) })
	secret, err := Parse("cmd:sh -c 'sleep 5 & sleep 5'")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	code, err := secret.CodeWithError(time.Unix(500, 0))
	if err == nil || code != "" {
		t.Fatalf("timed-out command = %q, err = %v", code, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timed-out command returned after %s; process tree was not terminated", elapsed)
	}
}

func TestConcurrentCommandRequestsShareOneHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell script")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "otp.sh")
	count := filepath.Join(dir, "count")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 0.15\nn=$(cat \"$1\" 2>/dev/null || echo 0)\necho $((n+1)) > \"$1\"\nprintf 654321\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(count, []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret, err := Parse("cmd:sh " + script + " " + count)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(600, 0)
	results := make(chan Result, 8)
	for range 8 {
		ch := secret.RequestAsync(now)
		go func() { results <- <-ch }()
	}
	for range 8 {
		result := <-results
		if result.Err != nil || result.Code != "654321" {
			t.Fatalf("result = %+v", result)
		}
	}
	got, err := os.ReadFile(count)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "1" {
		t.Fatalf("helper ran %s times for concurrent requests, want 1", strings.TrimSpace(string(got)))
	}
}

func TestCommandOutputIsBounded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell loop")
	}
	secret, err := Parse("cmd:i=0; while [ $i -lt 1000 ]; do printf '%0100d' 0; i=$((i+1)); done")
	if err != nil {
		t.Fatal(err)
	}
	result := <-secret.RequestAsync(time.Unix(7000, 0))
	if result.Err == nil || result.Code != "" {
		t.Fatalf("oversized helper result = %+v, want a bounded-output error and no code", result)
	}
	if !errors.Is(result.Err, ErrCommandOutput) {
		t.Fatalf("error = %v, want ErrCommandOutput", result.Err)
	}
}
