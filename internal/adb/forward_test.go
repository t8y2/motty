package adb

import (
	"reflect"
	"testing"
)

func TestForwardArgs(t *testing.T) {
	got, err := ForwardArgs(ForwardToDevice, 9222, 9222)
	if err != nil {
		t.Fatalf("ForwardArgs(forward) err = %v", err)
	}
	want := []string{"forward", "--no-rebind", "tcp:9222", "tcp:9222"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ForwardArgs(forward) = %v, want %v", got, want)
	}

	got, err = ForwardArgs(ReverseToHost, 8081, 3000)
	if err != nil {
		t.Fatalf("ForwardArgs(reverse) err = %v", err)
	}
	want = []string{"reverse", "--no-rebind", "tcp:8081", "tcp:3000"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ForwardArgs(reverse) = %v, want %v", got, want)
	}

	if _, err := ForwardArgs(ForwardToDevice, 0, 8080); err == nil {
		t.Fatal("ForwardArgs accepted port 0")
	}
	if _, err := ForwardArgs(ReverseToHost, 8080, 70000); err == nil {
		t.Fatal("ForwardArgs accepted port 70000")
	}
}

func TestRemoveForwardArgs(t *testing.T) {
	got, err := RemoveForwardArgs(ForwardToDevice, 9222)
	if err != nil || !reflect.DeepEqual(got, []string{"forward", "--remove", "tcp:9222"}) {
		t.Fatalf("RemoveForwardArgs(forward) = %v, %v", got, err)
	}
	got, err = RemoveForwardArgs(ReverseToHost, 8081)
	if err != nil || !reflect.DeepEqual(got, []string{"reverse", "--remove", "tcp:8081"}) {
		t.Fatalf("RemoveForwardArgs(reverse) = %v, %v", got, err)
	}
}

func TestParseForwardList(t *testing.T) {
	output := "R58M123 tcp:9222 tcp:9222\nR58M123 localabstract:chrome_devtools tcp:9222\n192.168.1.8:5555 tcp:8080 tcp:3000\n"
	got := ParseForwardList(output)
	want := []ForwardEntry{
		{Serial: "R58M123", Listen: 9222, Target: 9222},
		{Serial: "192.168.1.8:5555", Listen: 8080, Target: 3000},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseForwardList() = %+v, want %+v", got, want)
	}
}

func TestClassifyForwardOutput(t *testing.T) {
	cases := []struct {
		output string
		want   ForwardErrorKind
	}{
		{"adb: error: device unauthorized.", ForwardErrUnauthorized},
		{"adb: error: device offline", ForwardErrDeviceOffline},
		{"adb: error: more than one device/emulator", ForwardErrOther},
		{"adb: error: device 'R58M123' not found", ForwardErrDeviceMissing},
		{"adb: error: cannot bind listener: Address already in use", ForwardErrPortInUse},
		{"adb: error: cannot bind listener: Permission denied", ForwardErrOther},
		{"adb: error: cannot rebind existing socket", ForwardErrPortInUse},
		{"adb: error: unknown command", ForwardErrUnsupported},
		{"something else", ForwardErrOther},
	}
	for _, tc := range cases {
		if got := classifyForwardOutput(tc.output); got != tc.want {
			t.Errorf("classifyForwardOutput(%q) = %v, want %v", tc.output, got, tc.want)
		}
	}
}
