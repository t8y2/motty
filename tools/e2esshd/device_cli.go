package main

import (
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// serveDeviceCLI stands in for a network device's command line, as a switch
// serves it over SSH: a prompt, one command line at a time, the device's own
// echo and line editing, and no shell syntax. A line it does not know is
// answered the way a VRP device answers it, with a caret under the first
// column and an error, which is what a POSIX command wrapper would get.
func serveDeviceCLI(channel ssh.Channel) {
	const prompt = "<switch>"
	fmt.Fprint(channel, "\r\nInfo: The max number of VTY users is 5.\r\n"+prompt)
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
				command := strings.TrimSpace(string(line))
				line = line[:0]
				log.Printf("device-cli command=%q", command)
				fmt.Fprint(channel, "\r\n")
				switch {
				case command == "":
				case command == "display clock":
					fmt.Fprint(channel, time.Date(2026, 11, 30, 10, 4, 5, 0, time.UTC).Format("2006-01-02 15:04:05")+"\r\nMonday\r\nTime Zone(Default Zone Name) : UTC+00:00\r\n")
				case command == "quit":
					channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					channel.Close()
					return
				default:
					fmt.Fprint(channel, strings.Repeat(" ", len(prompt))+"^\r\nError: Unrecognized command found at '^' position.\r\n")
				}
				fmt.Fprint(channel, prompt)
			case 0x7f, 0x08:
				if len(line) > 0 {
					line = line[:len(line)-1]
					fmt.Fprint(channel, "\b \b")
				}
			default:
				if b >= 0x20 {
					line = append(line, b)
					channel.Write([]byte{b})
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				log.Printf("device-cli read: %v", err)
			}
			return
		}
	}
}
