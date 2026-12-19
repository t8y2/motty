package cmdhistory

import "time"

// MaxPerHost is how many commands are kept for one host; the least recently
// used are dropped first.
const MaxPerHost = 5000

// MaxExecutionsPerHost is how many individual runs are kept for one host; the
// oldest are dropped first.
const MaxExecutionsPerHost = 2000

// maxList bounds what one query returns, newest first.
const maxList = 20000

// Entry is one remembered command.
type Entry struct {
	Command string    `json:"command"`
	Used    time.Time `json:"used"`  // when it was last typed or picked
	Count   int       `json:"count"` // how many times
}

// Execution is one run of a command. ID names the run so the workbench can tie
// it to the live session and terminal line it was executed at; it is empty for
// records read from a file written before executions were kept.
type Execution struct {
	ID      string    `json:"id"`
	Host    string    `json:"host,omitempty"`
	Command string    `json:"command"`
	At      time.Time `json:"at"`
}
