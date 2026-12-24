package workbench

import "testing"

type isolatedReflowShell struct{ *fakeShell }

func (isolatedReflowShell) IsolatedScreenReflow() bool { return true }

func TestIsolatedScreenReflowShellReportsHostCapability(t *testing.T) {
	if isolatedScreenReflowShell(&fakeShell{}) {
		t.Fatal("a shell without the capability reported isolated screen reflow")
	}
	if !isolatedScreenReflowShell(isolatedReflowShell{&fakeShell{}}) {
		t.Fatal("a shell with the capability did not report isolated screen reflow")
	}
}
