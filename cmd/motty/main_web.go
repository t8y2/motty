//go:build js && wasm

package main

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"github.com/vivaui/viva/app"

	"motty/internal/diag"
	"motty/internal/sshconn"
	"motty/internal/webstate"
	"motty/internal/workbench"
	"motty/internal/wsconn"
)

var (
	relayURL   string
	relayToken string
)

func main() {
	params := query()
	relayToken = params.Get("token")
	relayURL = params.Get("relay")
	if relayURL == "" {
		scheme := "ws"
		if js.Global().Get("location").Get("protocol").String() == "https:" {
			scheme = "wss"
		}
		relayURL = scheme + "://" + js.Global().Get("location").Get("host").String() + "/relay"
	}
	shellURL := relayURL
	if index := strings.LastIndex(shellURL, "/relay"); index >= 0 {
		shellURL = shellURL[:index] + "/shell"
	} else {
		shellURL += "/shell"
	}
	js.Global().Set("mottyShellURL", shellURL)
	js.Global().Set("mottyRelayToken", relayToken)

	// The configuration and known hosts live on the relay; this seeds them
	// before the workbench reads its state and sends changes back after.
	webstate.Install()

	var invalidator app.Invalidator
	state := workbench.New(workbench.Options{
		KnownHostsPath: "/motty/known_hosts",
		StatePath:      "/motty/config.db",
		Invalidate:     invalidator.Invalidate,
		Invalidator:    &invalidator,
		Log:            diag.NewLog(400, 64<<10),
		Group:          workbench.NewGroup(),
		Dial:           webDial,
		DialDirect:     webDialDirect,
		ListenLocal:    webListenLocal,
		Post:           postToPage,
		PostAfter:      postAfterPage,
		// A browser answers its file dialogs with a Promise, so uploads and
		// downloads use the asynchronous pickers.
		PickFiles:          app.OpenFilesAsync,
		SaveTo:             app.SaveFileAsync,
		PickDirectoryFiles: app.OpenDirectoryFilesAsync,
	})
	var nativeInput app.TextInput
	resolveInput := func(context app.TextInputContext) *app.TextInput {
		if context.Terminal {
			return state.TerminalInput(context)
		}
		if input := state.SFTPInput(context); input != nil {
			return input
		}
		if input := state.SFTPTabInput(context); input != nil {
			return input
		}
		if input := state.DocumentTabInput(context); input != nil {
			return input
		}
		if input := state.RemoteToolsInput(context); input != nil {
			return input
		}
		if input := state.TerminalFindInput(context); input != nil {
			return input
		}
		if input := state.TerminalWordInput(context); input != nil {
			return input
		}
		if input := state.AIPanelInput(context); input != nil {
			return input
		}
		if input := state.NotesInput(context); input != nil {
			return input
		}
		editor := state.EditorFor(context.ID)
		if editor == nil {
			return nil
		}
		nativeInput = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
		return &nativeInput
	}

	window := state.WindowColor()
	if booted := js.Global().Get("mottyBooted"); booted.Type() == js.TypeFunction {
		// The page's loading screen has covered the module's download and
		// compile; the first frame paints within a frame of here.
		booted.Invoke()
	}
	err := app.RunCanvas(app.Config{
		Title:       "Motty",
		Width:       1400,
		Height:      900,
		MinWidth:    workbench.MinimumWindowWidth,
		MinHeight:   workbench.MinimumWindowHeight,
		Tree:        workbench.Tree(),
		TextInput:   resolveInput,
		Invalidator: &invalidator,
		OnWake:      state.Wake,
		ClearColor: app.Color{
			Red:   float64(window.Red),
			Green: float64(window.Green),
			Blue:  float64(window.Blue),
			Alpha: float64(window.Alpha),
		},
		Paint:      state.Paint,
		OnPointer:  state.Pointer,
		OnKey:      state.Key,
		OnShortcut: state.Shortcut,
		OnScroll:   state.Scroll,
		OnResize:   state.Resize,
	}, nil)
	if err != nil {
		js.Global().Call("alert", err.Error())
	}
}

// query reads the page's parameters: token and an optional relay URL.
func query() url.Values {
	location := js.Global().Get("location")
	values, err := url.ParseQuery(strings.TrimPrefix(location.Get("search").String(), "?"))
	if err != nil {
		return url.Values{}
	}
	return values
}

// webDial opens a connection. By default the browser runs the SSH core itself
// and routes its TCP streams through the relay; with ?core=server the relay
// owns the SSH core (ADR 0042) and the page only adapts the session protocol.
func webDial(config sshconn.Config) workbench.Connection {
	if query().Get("core") == "server" {
		return workbench.DialWeb(config, webSessionURL())
	}
	config.TargetDialContext = func(_ context.Context, endpoint sshconn.Endpoint) (net.Conn, error) {
		return dialRelay(endpoint.Host, endpoint.Port)
	}
	return workbench.NewConnection(sshconn.Dial(config))
}

// webSessionURL is the relay's session endpoint beside /relay.
func webSessionURL() string {
	base := relayURL
	if index := strings.LastIndex(base, "/relay"); index >= 0 {
		base = base[:index] + "/session"
	} else {
		base += "/session"
	}
	values := url.Values{}
	if relayToken != "" {
		values.Set("token", relayToken)
	}
	if encoded := values.Encode(); encoded != "" {
		base += "?" + encoded
	}
	return base
}

func dialRelay(host string, port uint16) (net.Conn, error) {
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))
	separator := "?"
	if strings.Contains(relayURL, "?") {
		separator = "&"
	}
	address := relayURL + separator +
		"target=" + url.QueryEscape(target) +
		"&token=" + url.QueryEscape(relayToken)
	return wsconn.Dial(address, 10*time.Second)
}

// webDialDirect routes a stream this client dials for itself — a remote
// desktop's server, or a remote forward's destination — through the relay the
// way webDial does for SSH, so VNC, RDP and remote forwards reach servers the
// browser itself cannot open a socket to.
func webDialDirect(_ context.Context, _, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("web: invalid desktop address " + address)
	}
	return dialRelay(host, uint16(port))
}

// webListenLocal binds a forward's listener on the relay, because a page has
// no sockets of its own. The programs that use the forward connect there.
func webListenLocal(_, address string) (net.Listener, error) {
	return wsconn.Listen(forwardSocketURL(), address, 10*time.Second)
}

// postToPage runs f on the page's event loop, never inline, so work the
// workbench schedules from another goroutine stays outside an input or paint
// callback.
func postToPage(f func()) {
	var callback js.Func
	callback = js.FuncOf(func(js.Value, []js.Value) any {
		callback.Release()
		f()
		return nil
	})
	js.Global().Call("setTimeout", callback, 0)
}

// postAfterPage runs f after d on the page's event loop and returns what
// cancels it.
func postAfterPage(d time.Duration, f func()) func() {
	var callback js.Func
	var once sync.Once
	release := func() { once.Do(callback.Release) }
	callback = js.FuncOf(func(js.Value, []js.Value) any {
		release()
		f()
		return nil
	})
	timer := js.Global().Call("setTimeout", callback, float64(d/time.Millisecond))
	return func() {
		js.Global().Call("clearTimeout", timer)
		release()
	}
}

// forwardSocketURL is the relay's forwarding control endpoint.
func forwardSocketURL() string {
	base := strings.Replace(relayURL, "/relay", "/forward", 1)
	separator := "?"
	if strings.Contains(base, "?") {
		separator = "&"
	}
	return base + separator + "token=" + url.QueryEscape(relayToken)
}
