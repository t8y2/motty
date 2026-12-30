//go:build js

package llm

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"syscall/js"
)

// platformClient routes provider requests through the relay that serves the
// page (POST /ai/http). A browser cannot open a socket to a provider and a
// cross-origin request would need the provider to allow CORS, so the server
// that already holds the page's trust performs the request and streams the
// answer back.
func platformClient(cfg Config) *http.Client {
	return &http.Client{Transport: relayTransport{
		proxyURL: cfg.ProxyURL, proxyPassword: cfg.ProxyPassword,
		customHeaders: len(cfg.Headers) != 0,
	}}
}

// relayRequest is the body of POST /ai/http.
type relayRequest struct {
	ProxyURL      string              `json:"proxyUrl,omitempty"`
	ProxyPassword string              `json:"proxyPassword,omitempty"`
	CustomHeaders bool                `json:"customHeaders,omitempty"`
	Method        string              `json:"method"`
	URL           string              `json:"url"`
	Headers       map[string][]string `json:"headers"`
	Body          string              `json:"body"`
}

type relayTransport struct {
	proxyURL, proxyPassword string
	customHeaders           bool
}

func (t relayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body := []byte(nil)
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	payload, err := json.Marshal(relayRequest{
		ProxyURL: t.proxyURL, ProxyPassword: t.proxyPassword,
		CustomHeaders: t.customHeaders,
		Method:        req.Method,
		URL:           req.URL.String(),
		Headers:       req.Header,
		Body:          base64.StdEncoding.EncodeToString(body),
	})
	if err != nil {
		return nil, err
	}
	token := js.Global().Get("mottyRelayToken").String()
	origin := js.Global().Get("location").Get("origin").String()
	address := origin + "/ai/http?token=" + url.QueryEscape(token)

	stream := &streamBody{wake: make(chan struct{}, 1)}
	finished := make(chan struct{})
	stream.finished = finished
	abort := func() {}
	if done := req.Context().Done(); done != nil {
		controller := js.Global().Get("AbortController").New()
		abort = func() { controller.Call("abort") }
		go func() {
			select {
			case <-done:
				abort()
			case <-finished:
			}
		}()
	}
	stream.abort = abort

	type headerResult struct {
		status int
		header http.Header
		err    error
	}
	headers := make(chan headerResult, 1)
	deliver := func(result headerResult) {
		select {
		case headers <- result:
		default:
		}
	}
	var onResponse, onError, onReadError js.Func
	onError = js.FuncOf(func(_ js.Value, args []js.Value) any {
		onError.Release()
		message := "the relay could not be reached"
		if len(args) > 0 && args[0].Type() == js.TypeObject {
			if text := args[0].Get("message"); text.Type() == js.TypeString && text.String() != "" {
				message = text.String()
			}
		}
		err := errors.New(message)
		deliver(headerResult{err: err})
		stream.finish(err)
		return nil
	})
	onReadError = js.FuncOf(func(_ js.Value, args []js.Value) any {
		onReadError.Release()
		message := "the answer was interrupted"
		if len(args) > 0 && args[0].Type() == js.TypeObject {
			if text := args[0].Get("message"); text.Type() == js.TypeString && text.String() != "" {
				message = text.String()
			}
		}
		stream.finish(errors.New(message))
		return nil
	})
	onResponse = js.FuncOf(func(_ js.Value, args []js.Value) any {
		onResponse.Release()
		response := args[0]
		status := response.Get("status").Int()
		result := headerResult{status: status, header: http.Header{}}
		var forEach js.Func
		forEach = js.FuncOf(func(_ js.Value, values []js.Value) any {
			if len(values) == 2 {
				result.header.Add(values[1].String(), values[0].String())
			}
			return nil
		})
		response.Get("headers").Call("forEach", forEach)
		forEach.Release()
		deliver(result)
		if response.Get("body").Type() == js.TypeNull {
			stream.finish(nil)
			return nil
		}
		reader := response.Get("body").Call("getReader")
		var pump js.Func
		pump = js.FuncOf(func(_ js.Value, values []js.Value) any {
			if len(values) == 0 || values[0].Type() != js.TypeObject {
				pump.Release()
				stream.finish(nil)
				return nil
			}
			result := values[0]
			if result.Get("done").Bool() {
				pump.Release()
				stream.finish(nil)
				return nil
			}
			chunk := result.Get("value")
			if chunk.Type() == js.TypeObject && chunk.Get("length").Int() > 0 {
				data := make([]byte, chunk.Get("length").Int())
				js.CopyBytesToGo(data, chunk)
				stream.push(data)
			}
			reader.Call("read").Call("then", pump, onReadError)
			return nil
		})
		reader.Call("read").Call("then", pump, onReadError)
		return nil
	})
	options := js.Global().Get("Object").New()
	options.Set("method", "POST")
	headersObject := js.Global().Get("Object").New()
	headersObject.Set("Content-Type", "application/json")
	options.Set("headers", headersObject)
	options.Set("body", string(payload))
	js.Global().Call("fetch", address, options).Call("then", onResponse).Call("catch", onError)

	ready := <-headers
	if ready.err != nil {
		stream.abort()
		return nil, ready.err
	}
	return &http.Response{
		Status:     fmt.Sprintf("%d %s", ready.status, http.StatusText(ready.status)),
		StatusCode: ready.status,
		Proto:      "HTTP/1.1",
		Header:     ready.header,
		Body:       stream,
		Request:    req,
	}, nil
}

// streamBody is the answer as it arrives. The browser's reader callbacks run
// on the page's event loop and must never block, so chunks are appended to a
// buffer and Read waits for the wake signal.
type streamBody struct {
	mu       sync.Mutex
	buffer   []byte
	err      error
	done     bool
	ended    bool
	wake     chan struct{}
	abort    func()
	finished chan struct{}
}

func (body *streamBody) push(data []byte) {
	body.mu.Lock()
	body.buffer = append(body.buffer, data...)
	body.mu.Unlock()
	select {
	case body.wake <- struct{}{}:
	default:
	}
}

func (body *streamBody) finish(err error) {
	body.mu.Lock()
	if body.ended {
		body.mu.Unlock()
		return
	}
	body.ended, body.done, body.err = true, true, err
	body.mu.Unlock()
	close(body.finished)
	select {
	case body.wake <- struct{}{}:
	default:
	}
}

func (body *streamBody) Read(p []byte) (int, error) {
	for {
		body.mu.Lock()
		if len(body.buffer) > 0 {
			n := copy(p, body.buffer)
			body.buffer = body.buffer[n:]
			body.mu.Unlock()
			return n, nil
		}
		if body.done {
			err := body.err
			body.mu.Unlock()
			if err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		body.mu.Unlock()
		<-body.wake
	}
}

func (body *streamBody) Close() error {
	body.abort()
	body.finish(errors.New("llm: the response was closed"))
	return nil
}
