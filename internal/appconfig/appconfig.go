// Package appconfig holds the application-wide constants shared by the desktop
// program, the browser build and the relay that stores the browser's
// configuration.
package appconfig

// ConfigFormat is the reader/writer compatibility epoch of the configuration
// store (see internal/configstore). A build reads a store of this epoch or
// older and refuses a newer one; the desktop, the browser build and the relay
// must agree on it.
const ConfigFormat = 32
