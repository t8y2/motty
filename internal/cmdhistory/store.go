package cmdhistory

import "time"

// MaxPerHost is how many commands are kept for one host; the least recently
// used are dropped first.
const MaxPerHost = 5000

// maxList bounds what one query returns, newest first.
const maxList = 20000

// Entry is one remembered command.
type Entry struct {
	Command string    `json:"command"`
	Used    time.Time `json:"used"`  // when it was last typed or picked
	Count   int       `json:"count"` // how many times
}
