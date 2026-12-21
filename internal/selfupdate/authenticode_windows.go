package selfupdate

import (
	"debug/pe"
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	wintrust          = windows.NewLazySystemDLL("wintrust.dll")
	verifyTrust       = wintrust.NewProc("WinVerifyTrust")
	providerFromState = wintrust.NewProc("WTHelperProvDataFromStateData")
	signerFromChain   = wintrust.NewProc("WTHelperGetProvSignerFromChain")
	certFromChain     = wintrust.NewProc("WTHelperGetProvCertFromChain")
	nameToString      = windows.NewLazySystemDLL("crypt32.dll").NewProc("CertNameToStrW")
)

func authenticodeSubject(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	if err := verifyTrust.Find(); err != nil {
		return "", err
	}
	file := windows.WinTrustFileInfo{FilePath: name}
	file.Size = uint32(unsafe.Sizeof(file))
	data := windows.WinTrustData{
		UIChoice:                        windows.WTD_UI_NONE,
		UnionChoice:                     windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file),
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
	}
	data.Size = uint32(unsafe.Sizeof(data))
	// Capture both the LONG verdict and GetLastError in the same call. In
	// particular, a provider failure can also return TRUST_E_NOSIGNATURE.
	call := func() (syscall.Errno, error) {
		status, _, last := verifyTrust.Call(uintptr(windows.InvalidHWND),
			uintptr(unsafe.Pointer(&windows.WINTRUST_ACTION_GENERIC_VERIFY_V2)), uintptr(unsafe.Pointer(&data)))
		return syscall.Errno(uint32(status)), last
	}
	status, last := call()
	var subject string
	if status == 0 {
		subject, err = verifiedSubject(data.StateData)
	} else {
		err = fmt.Errorf("WinVerifyTrust (0x%08x): %w", uint32(status), status)
		if status == syscall.Errno(windows.TRUST_E_NOSIGNATURE) && last != status {
			err = fmt.Errorf("%w; GetLastError: %w", err, last)
		}
	}
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	if code, _ := call(); code != 0 {
		return "", errors.Join(err, fmt.Errorf("WinVerifyTrust close (0x%08x): %w", uint32(code), code))
	}
	// Only the verification verdict qualifies, never GetLastError or a close failure.
	if status == syscall.Errno(windows.CERT_E_UNTRUSTEDROOT) {
		return "", fmt.Errorf("%w: %w", errUntrustedRoot, err)
	}
	if status == syscall.Errno(windows.TRUST_E_NOSIGNATURE) && last == status {
		if check := checkUnsignedPE(path); check != nil {
			return "", errors.Join(err, check)
		}
		return "", ErrUnsigned
	}
	return subject, err
}

// Even a malformed certificate table can look unsigned to the provider.
// Only a recognizable PE with no certificate table qualifies for the exception.
func checkUnsignedPE(path string) error {
	f, err := pe.Open(path)
	if err != nil {
		return fmt.Errorf("checking PE certificate table: %w", err)
	}
	defer f.Close()
	var table pe.DataDirectory
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader32:
		table = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
	case *pe.OptionalHeader64:
		table = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
	default:
		return errors.New("missing PE optional header")
	}
	if table != (pe.DataDirectory{}) {
		return errors.New("unrecognized Authenticode certificate table")
	}
	return nil
}

// Only the leading fields of CRYPT_PROVIDER_CERT are needed. The provider
// owns these pointers until WTD_STATEACTION_CLOSE.
type providerCert struct {
	size uint32
	cert *windows.CertContext
}

func verifiedSubject(state windows.Handle) (string, error) {
	if state == 0 {
		return "", errors.New("WinVerifyTrust returned no provider state")
	}
	for _, proc := range []*windows.LazyProc{providerFromState, signerFromChain, certFromChain, nameToString} {
		if err := proc.Find(); err != nil {
			return "", err
		}
	}
	provider, _, err := providerFromState.Call(uintptr(state))
	if provider == 0 {
		return "", fmt.Errorf("WTHelperProvDataFromStateData: %w", err)
	}
	// The verified primary signer and leaf, never a timestamp countersigner
	// or a certificate independently selected from the file.
	signer, _, err := signerFromChain.Call(provider, 0, 0, 0)
	if signer == 0 {
		return "", fmt.Errorf("WTHelperGetProvSignerFromChain: %w", err)
	}
	addr, _, err := certFromChain.Call(signer, 0)
	if addr == 0 {
		return "", fmt.Errorf("WTHelperGetProvCertFromChain: %w", err)
	}
	leaf := *(**providerCert)(unsafe.Pointer(&addr))
	if leaf.size < uint32(unsafe.Sizeof(*leaf)) || leaf.cert == nil || leaf.cert.CertInfo == nil {
		return "", errors.New("missing Authenticode leaf certificate")
	}
	// Match the full X.500 subject in reverse RDN order, as in
	// X509Certificate2.Subject. A display name alone is not unique.
	const x500Reverse = 3 | 0x02000000 // CERT_X500_NAME_STR | CERT_NAME_STR_REVERSE_FLAG
	subject := &leaf.cert.CertInfo.Subject
	if subject.Size == 0 || subject.Data == nil {
		return "", errors.New("empty Authenticode subject")
	}
	format := func(buf *uint16, n uintptr) (uintptr, error) {
		size, _, err := nameToString.Call(windows.X509_ASN_ENCODING, uintptr(unsafe.Pointer(subject)), x500Reverse, uintptr(unsafe.Pointer(buf)), n)
		if size == 0 {
			return 0, fmt.Errorf("CertNameToStrW: %w", err)
		}
		return size, nil
	}
	size, err := format(nil, 0)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, size)
	if _, err := format(&buf[0], size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}
