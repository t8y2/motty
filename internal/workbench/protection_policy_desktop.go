//go:build !js

package workbench

// lockWithoutVerifier keeps a profile locked when its verifier cannot be read:
// a damaged or missing file must not silently unlock a profile that had a
// master password.
const lockWithoutVerifier = true
