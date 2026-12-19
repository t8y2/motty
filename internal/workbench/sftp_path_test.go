package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/text"
)

func TestSFTPQuotedAddress(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	local := filepath.Join(dir, "two words")
	if err := os.Mkdir(local, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		view        *sftpView
		input, want string
	}{
		{w.testLocalView(), `"` + local + `"`, local},
		{w.testRemoteView(), `"/home/test/docs"`, "/home/test/docs"},
	} {
		folder := tc.view.active()
		*folder.pathInput() = *text.NewEditor(tc.input)
		state.submitSFTPPath(tc.view)
		dualWait(t, state, w, host.windows[0].view, func() bool {
			return !tc.view.busy && folder.navigation.id == 0
		})
		if folder.path != tc.want {
			t.Errorf("submitting %q opened %q, want %q", tc.input, folder.path, tc.want)
		}
	}
}

func TestUnquoteSFTPPath(t *testing.T) {
	for input, want := range map[string]string{
		`"C:\Program Files\tools"`: `C:\Program Files\tools`,
		`' notes '`:                " notes ",
		`""`:                       "",
		`"docs'`:                   `"docs'`,
		`"`:                        `"`,
		`a"b`:                      `a"b`,
		` file `:                   ` file `,
	} {
		if got := unquoteSFTPPath(input); got != want {
			t.Errorf("unquoteSFTPPath(%q) = %q, want %q", input, got, want)
		}
	}
}
