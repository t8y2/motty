//go:build darwin || windows || linux

package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	"motty/internal/serial"
)

// serialPickerHit finds the first painted hit with the role and label.
func serialPickerHit(view *headless.Session, role gfx.Role, label string) (gfx.Hit, bool) {
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == role && hit.Label == label {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// serialPickerClick presses the centre of a hit and settles the next frame, as
// a person's click would.
func serialPickerClick(t *testing.T, view *headless.Session, hit gfx.Hit) {
	t.Helper()
	x, y := hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
	if err := view.Click(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
}

// TestSerialPortsPickerShowsDeviceNames drives the host dialog to the serial
// port picker and checks each offered port carries the name the system gives
// its device beside the device, and a port without one is the device alone.
// Set MOTTY_SERIAL_PORTS_SCREENSHOTS to a directory to keep the open picker as
// a picture.
func TestSerialPortsPickerShowsDeviceNames(t *testing.T) {
	previous := serialPorts
	serialPorts = func() []serial.Port {
		return []serial.Port{
			{Device: "COM3", Description: "USB Serial Port"},
			{Device: "COM11", Description: "WCH USB-SERIAL Ch B"},
			{Device: "COM12"},
		}
	}
	t.Cleanup(func() { serialPorts = previous })

	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	view, err := headless.Open(app.Config{
		Width: 1200, Height: 900, Tree: Tree(), Paint: state.Paint,
		OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	}, nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	add, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAddHost)
	if !ok {
		t.Fatal("no add-host control is painted")
	}
	serialPickerClick(t, view, add)

	serialChoice, ok := serialPickerHit(view, gfx.RoleRadio, state.messages.Tools.ProtocolSerial)
	if !ok {
		t.Fatalf("no %q choice is painted", state.messages.Tools.ProtocolSerial)
	}
	serialPickerClick(t, view, serialChoice)

	picker, ok := serialPickerHit(view, gfx.RoleCombobox, state.messages.Tools.PortsPicker)
	if !ok {
		t.Fatalf("no %q picker is painted", state.messages.Tools.PortsPicker)
	}
	serialPickerClick(t, view, picker)

	offered := map[string]bool{}
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == gfx.RoleOption {
			offered[hit.Label] = true
		}
	}
	for _, want := range []string{"COM3 · USB Serial Port", "COM11 · WCH USB-SERIAL Ch B", "COM12"} {
		if !offered[want] {
			t.Fatalf("the open picker offers %v, want %q", offered, want)
		}
	}

	if dir := os.Getenv("MOTTY_SERIAL_PORTS_SCREENSHOTS"); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := view.Screenshot(filepath.Join(dir, "serial-ports-picker.png")); err != nil {
			t.Fatal(err)
		}
	}
}
