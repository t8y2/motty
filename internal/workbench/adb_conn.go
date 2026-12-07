package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"motty/internal/adb"
	"motty/internal/i18n"
	"motty/internal/localshell"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// adbConn is the Connection of an Android device tab. There is no ssh server
// and no handshake worth showing: the tab is connected once adb lists the
// device in the "device" state, its terminal runs `adb shell`, and its file
// panel runs commands and streams through the same adb executable.
type adbConn struct {
	mu       sync.Mutex
	status   sshconn.Status
	client   adb.Client
	serial   string
	messages i18n.ToolsMessages
	notify   func()
	cancel   context.CancelFunc
}

// newADBConn starts checking that adb knows the device and returns at once, so
// the tab shows the connection page while adb answers.
func (state *State) newADBConn(host Host, notify func()) *adbConn {
	ctx, cancel := context.WithCancel(context.Background())
	conn := &adbConn{
		client:   adb.Client{},
		serial:   host.Address,
		messages: state.messages.Tools,
		notify:   notify,
		cancel:   cancel,
		status:   sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting},
	}
	go conn.run(ctx)
	return conn
}

func (conn *adbConn) run(ctx context.Context) {
	err := conn.check(ctx)
	conn.mu.Lock()
	conn.status.Version++
	switch {
	case ctx.Err() != nil:
		conn.status.Phase = sshconn.PhaseClosed
	case err != nil:
		conn.status.Phase = sshconn.PhaseFailed
		conn.status.Err = err
	default:
		conn.status.Phase = sshconn.PhaseConnected
		conn.status.Method = "adb"
	}
	conn.mu.Unlock()
	if conn.notify != nil {
		conn.notify()
	}
}

// check finds the device adb was asked for. A wireless selector is connected
// first; the device list is the answer either way, so a connect that fails to
// add anything still reports the missing or unauthorized device.
func (conn *adbConn) check(ctx context.Context) error {
	if adb.IsNetworkSelector(conn.serial) {
		_ = conn.client.Connect(ctx, conn.serial)
	}
	devices, err := conn.client.Devices(ctx)
	if err != nil {
		return err
	}
	for _, device := range devices {
		if device.Serial != conn.serial {
			continue
		}
		if device.State == "device" {
			return nil
		}
		return errors.New(fmt.Sprintf(conn.messages.ADBDeviceStateFmt, device.Serial, device.State))
	}
	return errors.New(fmt.Sprintf(conn.messages.ADBDeviceMissingFmt, conn.serial))
}

func (conn *adbConn) Status() sshconn.Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

func (conn *adbConn) TrustHostKey(bool)          {}
func (conn *adbConn) RejectHostKey()             {}
func (conn *adbConn) SubmitPassword(string)      {}
func (conn *adbConn) SubmitAnswers([]string)     {}
func (conn *adbConn) SubmitKeyPassphrase(string) {}
func (conn *adbConn) SkipIdentity()              {}

// Cancel stops the device check. The shell is the terminal's to close.
func (conn *adbConn) Cancel() { conn.cancel() }

// OpenShell runs the device's interactive shell in a local pty.
func (conn *adbConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	executable, err := conn.client.Executable()
	if err != nil {
		return nil, err
	}
	shell, err := localshell.Start(localshell.Config{
		Shell:       executable,
		Args:        []string{"-s", conn.serial, "shell", "-t"},
		Cols:        config.Cols,
		Rows:        config.Rows,
		PixelWidth:  config.PixelWidth,
		PixelHeight: config.PixelHeight,
	})
	if err != nil {
		return nil, err
	}
	return shell, nil
}

// OpenSFTP opens the device's files. The panel uses the same lookup as the
// terminal, so a host with adb on its PATH stays connected while the window is.
func (conn *adbConn) OpenSFTP() (sftpclient.Remote, error) {
	executable, err := conn.client.Executable()
	if err != nil {
		return nil, err
	}
	return sftpclient.OpenDevice(adb.Runner{ADB: executable, Serial: conn.serial}), nil
}

// RunCommand runs one bounded command in the device shell.
func (conn *adbConn) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	executable, err := conn.client.Executable()
	if err != nil {
		return nil, err
	}
	return conn.client.Output(ctx, executable, conn.serial, command, limit)
}

func (conn *adbConn) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *adbConn) DialShellContext(context.Context, string, string) (net.Conn, error) {
	return nil, errNoServer
}

func (conn *adbConn) Listen(string, string) (net.Listener, error) { return nil, errNoServer }

func (conn *adbConn) ListenContext(context.Context, string, string, func(net.Listener) error) (net.Listener, error) {
	return nil, errNoServer
}

func (conn *adbConn) Exec(context.Context, string, int) (sshconn.ExecResult, error) {
	return sshconn.ExecResult{}, errNoServer
}

func (conn *adbConn) StreamCommand(context.Context, string, int, func([]byte) bool) error {
	return errNoServer
}
