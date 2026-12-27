package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
)

// One signed-in page owns each question. Disconnecting, signing out or
// timing out denies it. Never replay an unanswered command to another tab.
type webApprovals struct {
	auth  *auth
	token string
	mu    sync.Mutex
	pages []*approvalPage
}

type approvalPage struct {
	request *http.Request
	socket  *websocket.Conn
	write   sync.Mutex
	pending map[string]chan mcp.Answer
	done    chan struct{}
}

func (a *webApprovals) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !authorize(w, r, a.token) {
		return
	}
	upgrader := a.auth.upgrader()
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(4096)
	page := &approvalPage{request: r, socket: conn, pending: make(map[string]chan mcp.Answer), done: make(chan struct{})}
	a.mu.Lock()
	a.pages = append(a.pages, page)
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.pages = slices.DeleteFunc(a.pages, func(p *approvalPage) bool { return p == page })
		close(page.done)
		a.mu.Unlock()
	}()
	for {
		var answer mcp.Answer
		if conn.ReadJSON(&answer) != nil || !a.valid(page) {
			return
		}
		a.mu.Lock()
		if reply := page.pending[answer.ID]; reply != nil {
			delete(page.pending, answer.ID)
			reply <- answer
		}
		a.mu.Unlock()
	}
}

func (a *webApprovals) valid(p *approvalPage) bool {
	return !a.auth.enabled() || a.auth.authenticated(nil, p.request)
}

func (p *approvalPage) send(prompt mcp.Approval) error {
	p.write.Lock()
	defer p.write.Unlock()
	_ = p.socket.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return p.socket.WriteJSON(prompt)
}

func (a *webApprovals) ask(ctx context.Context, req gate.Request) (bool, string, error) {
	id := rand.Text()
	reply := make(chan mcp.Answer, 1)
	a.mu.Lock()
	var page *approvalPage
	for i := len(a.pages) - 1; i >= 0; i-- {
		p := a.pages[i]
		if a.valid(p) {
			page = p
			page.pending[id] = reply
			break
		}
	}
	a.mu.Unlock()
	if page == nil {
		return false, "", errors.New("no signed-in Motty Web page to approve this action")
	}
	defer func() {
		a.mu.Lock()
		delete(page.pending, id)
		a.mu.Unlock()
	}()
	if err := page.send(mcp.Approval{ID: id, Request: &req}); err != nil {
		return false, "", err
	}
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	select {
	case ans := <-reply:
		return ans.Approved, ans.Text, ctx.Err()
	case <-page.done:
		return false, "", errors.New("approval page disconnected")
	case <-ctx.Done():
	case <-timer.C:
	}
	_ = page.send(mcp.Approval{ID: id})
	return false, "", errors.New("approval expired")
}
