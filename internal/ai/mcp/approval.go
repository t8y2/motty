package mcp

import "motty/internal/ai/gate"

// Web approvals travel only on an authenticated browser connection.
// A nil request withdraws an unanswered prompt.
type Approval struct {
	ID      string
	Request *gate.Request
}

type Answer struct {
	ID       string
	Approved bool
	Text     string
}
