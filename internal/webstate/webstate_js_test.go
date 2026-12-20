//go:build js && wasm

package webstate

import (
	"syscall/js"
	"testing"
)

func TestInstallWaitsForConcurrentReads(t *testing.T) {
	global := js.Global()
	if global.Get("location").IsUndefined() {
		global.Set("location", map[string]any{"origin": "http://localhost"})
		defer global.Delete("location")
	}

	// The browser can only deliver loadend after Go yields. All three
	// requests should have started by the time the first one completes.
	started, firstBatch, finished := 0, 0, 0
	finish := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if finished == 0 {
			firstBatch = started
		}
		finished++
		args[0].Call("onloadend")
		return nil
	})
	defer finish.Release()
	open := js.FuncOf(func(xhr js.Value, args []js.Value) any {
		xhr.Set("async", args[2])
		return nil
	})
	defer open.Release()
	header := js.FuncOf(func(js.Value, []js.Value) any { return nil })
	defer header.Release()
	send := js.FuncOf(func(xhr js.Value, _ []js.Value) any {
		xhr.Set("status", 200)
		xhr.Set("responseText", "{}")
		if xhr.Get("async").Bool() {
			started++
			global.Call("setTimeout", finish, 0, xhr)
		}
		return nil
	})
	defer send.Release()
	constructor := js.FuncOf(func(xhr js.Value, _ []js.Value) any {
		xhr.Set("open", open)
		xhr.Set("setRequestHeader", header)
		xhr.Set("send", send)
		return nil
	})
	defer constructor.Release()
	if global.Call("hasOwnProperty", "XMLHttpRequest").Bool() {
		original := global.Get("XMLHttpRequest")
		defer global.Set("XMLHttpRequest", original)
	} else {
		defer global.Delete("XMLHttpRequest")
	}
	global.Set("XMLHttpRequest", constructor)

	Install()
	if firstBatch != 3 || finished != 3 {
		t.Fatalf("started %d async reads before first response, completed %d before Install returned, want 3 each", firstBatch, finished)
	}
}
