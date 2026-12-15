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
	conn   ssh.Conn
	// sessions counts the session channels accepted on this transport. With
	// E2E_BASTION_TEAR_ON_EXTRA=1 an appliance closes the whole connection when
	// the asset shell exits if any session channel other than the interactive
	// shell was opened on it.
	sessions int
}

func newBastionState(assets []string, conn ssh.Conn) *bastionState {
	return &bastionState{assets: assets, conn: conn}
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

// sessionOpened records one accepted session channel on this transport.
func (bastion *bastionState) sessionOpened() {
	bastion.mu.Lock()
	bastion.sessions++
	bastion.mu.Unlock()
}

// extraSessions reports whether more than the interactive shell channel was
// accepted on this transport.
func (bastion *bastionState) extraSessions() bool {
	bastion.mu.Lock()
	defer bastion.mu.Unlock()
	return bastion.sessions > 1
}

// release returns the transport to its menu, so the next pick can choose
// another asset.
func (bastion *bastionState) release() {
	bastion.mu.Lock()
	bastion.chosen = ""
	bastion.mu.Unlock()
}

// close closes the transport the way an appliance does when an asset shell
// leaves it in a state it will not carry back to the menu.
func (bastion *bastionState) closeTransport() {
	bastion.mu.Lock()
	conn := bastion.conn
	bastion.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// names lists the assets the menu offers.
func (bastion *bastionState) names() []string {
	bastion.mu.Lock()
	defer bastion.mu.Unlock()
	return append([]string(nil), bastion.assets...)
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

// renderBastionPrompt draws the asset menu, an asset's prompt or the
// connected prompt. E2E_BASTION_MENU=1 draws the menu the way an appliance
// does: a box of help text over a table of assets, with the cursor at the end
// of a sentence of that help, not on a prompt ending in ">". What is typed at
// it is taken as an asset's name, and the log says for each line whether it
// named one.
func renderBastionPrompt(channel ssh.Channel, bastion *bastionState, asset string) {
	menu := asset == "" && os.Getenv("E2E_BASTION_MENU") == "1"
	if menu {
		fmt.Fprint(channel, "\r\n\x1b[2J\x1b[H+-AuthAgent-+\r\n")
		fmt.Fprint(channel, "| Move: Use the cursor keys, or \"j\" to go down, \"k\" to go up. |\r\n")
		fmt.Fprint(channel, "NUM  NAME   IP:PORT        PROTO  USER  GROUP\r\n")
		for index, name := range bastion.names() {
			fmt.Fprintf(channel, " %-4d %-6s 10.0.0.%d:22      ssh    root  prod\r\n", index+1, name, index+1)
		}
		fmt.Fprint(channel, "\r\n[Search]\r\n")
		fmt.Fprint(channel, "\"  Sorting: Use \"ctrl+s\" to change sorting mode between IP and NAME, and \"s\" to reverse the list.")
	} else if asset == "" {
		fmt.Fprint(channel, "\r\nasset> ")
	} else {
		fmt.Fprintf(channel, "\r\nconnected to %s\r\n%s> ", asset, asset)
	}
}

// serveBastion serves the asset menu, then the chosen asset's prompt. A
// transport that has already picked one starts there, which is what makes a
// borrowed transport skip the menu.
func serveBastion(channel ssh.Channel, bastion *bastionState) {
	defer channel.Close()
	asset := bastion.asset()
	menu := asset == "" && os.Getenv("E2E_BASTION_MENU") == "1"
	renderBastionPrompt(channel, bastion, asset)
	buf := make([]byte, 256)
	var line []byte
	var escape bool // inside the CSI sequence of a cursor key
	for {
		n, err := channel.Read(buf)
		for _, b := range buf[:n] {
			if escape {
				if b >= 0x40 && b <= 0x7e {
					escape = false
				}
				continue
			}
			switch b {
			case 0x1b:
				escape = true
			case '\r', '\n':
				if b == '\n' && len(line) == 0 {
					continue // the LF of a CRLF
				}
				name := strings.TrimSpace(string(line))
				line = line[:0]
				fmt.Fprint(channel, "\r\n")
				if asset != "" {
					if name == "exit" && os.Getenv("E2E_BASTION_TEAR_ON_EXTRA") == "1" {
						if bastion.extraSessions() {
							log.Printf("bastion exit closed transport with extra session channel")
							bastion.closeTransport()
							return
						}
						log.Printf("bastion exit returned to menu")
						asset = ""
						bastion.release()
						renderBastionPrompt(channel, bastion, asset)
						continue
					}
					fmt.Fprintf(channel, "%s> ", asset)
					continue
				}
				if menu && bastion.bind(name) {
					// The menu takes the typed name as its search: no echo of its own.
					asset = name
					log.Printf("bastion asset=%s", asset)
					fmt.Fprintf(channel, "connected to %s\r\n%s> ", asset, asset)
					continue
				}
				if menu {
					// Anything else typed at the menu is taken as the search: it
					// names no asset.
					log.Printf("bastion search=%q", name)
					fmt.Fprintf(channel, "\r\nno asset %q\r\n", name)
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
