package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// bastionState stands in for a bastion that binds every channel of one SSH
// transport to the asset picked on it, as appliances such as JumpServer do. The
// first shell asks which asset to open; every later shell on the same transport
// starts in that asset instead of the menu, so a client that borrows another
// tab's transport lands on the asset that tab picked (E2E_BASTION_ASSETS).
type bastionState struct {
	mu     sync.Mutex
	assets []string
	chosen string
}

func newBastionState(assets []string) *bastionState {
	return &bastionState{assets: assets}
}

// asset is the asset this transport is bound to, empty before it picks one.
func (bastion *bastionState) asset() string {
	bastion.mu.Lock()
	defer bastion.mu.Unlock()
	return bastion.chosen
}

// bind attaches the transport to an asset the menu offers, and reports whether
// the name was one of them. The first pick wins: later channels share it.
func (bastion *bastionState) bind(name string) bool {
	bastion.mu.Lock()
	defer bastion.mu.Unlock()
	if bastion.chosen != "" {
		return bastion.chosen == name
	}
	for _, asset := range bastion.assets {
		if asset == name {
			bastion.chosen = name
			return true
		}
	}
	return false
}

// bastionSFTPRoot is the working directory an SFTP subsystem serves on a
// transport. With E2E_BASTION_SFTP=1 the bastion stands in for an appliance
// whose file system belongs to the asset the transport is bound to: a transport
// that has picked an asset serves that asset's directory, and one that has not
// (such as a second connection a client opens behind the user's back) serves
// the bastion's own directory. Without it every transport serves sftpRoot, so
// existing checks that only care about one directory keep working.
func bastionSFTPRoot(sftpRoot string, bastion *bastionState) string {
	if os.Getenv("E2E_BASTION_SFTP") != "1" || bastion == nil {
		return sftpRoot
	}
	if asset := bastion.asset(); asset != "" {
		return filepath.Join(sftpRoot, asset)
	}
	return filepath.Join(sftpRoot, "bastion")
}

// serveBastion serves the asset menu, then the chosen asset's prompt. A
// transport that has already picked one starts there, which is what makes a
// borrowed transport skip the menu.
func serveBastion(channel ssh.Channel, bastion *bastionState) {
	defer channel.Close()
	asset := bastion.asset()
	if asset == "" {
		fmt.Fprint(channel, "\r\nasset> ")
	} else {
		fmt.Fprintf(channel, "\r\nconnected to %s\r\n%s> ", asset, asset)
	}
	buf := make([]byte, 256)
	var line []byte
	for {
		n, err := channel.Read(buf)
		for _, b := range buf[:n] {
			switch b {
			case '\r', '\n':
				if b == '\n' && len(line) == 0 {
					continue // the LF of a CRLF
				}
				name := strings.TrimSpace(string(line))
				line = line[:0]
				fmt.Fprint(channel, "\r\n")
				if asset != "" {
					fmt.Fprintf(channel, "%s> ", asset)
					continue
				}
				if !bastion.bind(name) {
					fmt.Fprintf(channel, "unknown asset %q\r\nasset> ", name)
					continue
				}
				asset = name
				log.Printf("bastion asset=%s", asset)
				fmt.Fprintf(channel, "connected to %s\r\n%s> ", asset, asset)
			case 0x7f, 0x08:
				if len(line) > 0 {
					line = line[:len(line)-1]
					fmt.Fprint(channel, "\b \b")
				}
			case 3:
				log.Printf("bastion interrupt")
			default:
				if b >= 0x20 {
					line = append(line, b)
					channel.Write([]byte{b})
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				log.Printf("bastion read: %v", err)
			}
			return
		}
	}
}
