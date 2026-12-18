//go:build js && wasm

package workbench

// A browser profile starts without a verifier file, and a page that reloads
// cannot keep one. Only a verifier this page created locks it.
const lockWithoutVerifier = false
