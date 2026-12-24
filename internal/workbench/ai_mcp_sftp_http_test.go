package workbench

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type mcpHTTPTestResult struct {
	IsError bool `json:"isError"`
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
}

func mcpHTTPToolCall(t *testing.T, state *State, address, token, name, args string, answer ...bool) mcpHTTPTestResult {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
	type reply struct {
		result mcpHTTPTestResult
		err    error
	}
	done := make(chan reply, 1)
	go func() {
		request, err := http.NewRequest(http.MethodPost, address, strings.NewReader(body))
		if err != nil {
			done <- reply{err: err}
			return
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		// Each call is its own tool call: a pooled connection from before a
		// settings change would reach the server this test just restarted and
		// fail with EOF.
		client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		response, err := client.Do(request)
		if err != nil {
			done <- reply{err: err}
			return
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			done <- reply{err: err}
			return
		}
		var out struct {
			Result mcpHTTPTestResult `json:"result"`
			Error  json.RawMessage   `json:"error"`
		}
		err = json.Unmarshal(data, &out)
		if err == nil && (response.StatusCode != http.StatusOK || len(out.Error) != 0) {
			err = fmt.Errorf("HTTP %d: %s", response.StatusCode, data)
		}
		done <- reply{result: out.Result, err: err}
	}()
	deadline := time.NewTimer(6 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case response := <-done:
			if response.err != nil {
				t.Fatal(response.err)
			}
			if len(response.result.Content) == 0 {
				t.Fatal("MCP returned no tool result")
			}
			return response.result
		case <-ticker.C:
			state.Wake()
			if len(answer) > 0 && len(state.ai.approvals) > 0 {
				state.aiAnswerApproval(answer[0])
				answer = answer[1:]
			}
		case <-deadline.C:
			t.Fatal("HTTP MCP call did not finish")
		}
	}
}
