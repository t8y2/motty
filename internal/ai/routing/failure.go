package routing

import (
	"encoding/json"
	"errors"
	"fmt"
	"motty/internal/ai/llm"
	"net"
	"strings"
)

// Classify preserves the same rule inputs for local and relay-hosted runs.
func Classify(err error) Failure {
	f := Failure{Message: err.Error()}
	var h *llm.HTTPError
	var n net.Error
	if errors.As(err, &h) {
		f.HTTP = h.StatusCode
		f.Message = h.Body
		var v struct {
			Error struct {
				Code any
				Type string
			}
		}
		if json.Unmarshal([]byte(h.Body), &v) == nil {
			f.Code = v.Error.Type
			if v.Error.Code != nil {
				f.Code = fmt.Sprint(v.Error.Code)
			}
		}
	} else if errors.As(err, &n) && n.Timeout() {
		f.Network = "timeout"
	} else if strings.Contains(err.Error(), "reset") {
		f.Network = "reset"
	} else if errors.As(err, &n) {
		f.Network = "connect"
	} else {
		f.Network = "stream"
	}
	return f
}
