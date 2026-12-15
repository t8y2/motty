package workbench

import (
	"testing"

	"motty/internal/remotestats"
)

func TestDeviceVendorOfBanner(t *testing.T) {
	for banner, want := range map[string]remotestats.DeviceVendor{
		"SSH-2.0-HUAWEI-1.5":                     remotestats.DeviceVRP,
		"SSH-2.0-VRP-1.0":                        remotestats.DeviceVRP,
		"SSH-2.0-Cisco-1.25":                     remotestats.DeviceIOS,
		"SSH-1.99-Cisco-1.25":                    remotestats.DeviceIOS,
		"SSH-2.0-Comware-7.1.064":                remotestats.DeviceComware,
		"SSH-2.0-H3C-Comware-7.1.064":            remotestats.DeviceComware,
		"SSH-2.0-ROSSSH":                         0,
		"SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13": 0,
		"":                                       0,
	} {
		session := &Session{serverVersion: banner}
		if got := deviceVendorOf(session); got != want {
			t.Errorf("deviceVendorOf(%q) = %v, want %v", banner, got, want)
		}
	}
}

func TestDeviceConsoleSession(t *testing.T) {
	for _, test := range []struct {
		session *Session
		want    bool
	}{
		{&Session{deviceConsole: true}, true},
		{&Session{serverVersion: "SSH-2.0-HUAWEI-1.5"}, true},
		{&Session{serverVersion: "SSH-2.0-Cisco-1.25"}, true},
		{&Session{serverVersion: "SSH-2.0-H3C-Comware-7.1.064"}, true},
		{&Session{serverVersion: "SSH-2.0-OpenSSH_9.6p1"}, false},
		{&Session{}, false},
		{nil, false},
	} {
		if got := deviceConsoleSession(test.session); got != test.want {
			t.Errorf("deviceConsoleSession(%+v) = %v, want %v", test.session, got, test.want)
		}
	}
}
