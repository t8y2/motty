package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/sftpclient"
)

func TestSFTPSaveAsProtectsChosenTarget(t *testing.T) {
	for _, scenario := range []string{"new", "edited", "replaced", "keep both", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			state, session, _, remote := openTestSFTP(t)
			view := session.files
			state.sftpDownloadDirectory = ""
			target := filepath.Join(t.TempDir(), "custom.txt")
			if scenario != "new" {
				if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return target, nil }
			dst := target
			if scenario == "keep both" {
				dst = filepath.Join(filepath.Dir(target), "custom (1).txt")
			}
			source := &changingDownloadRemote{workbenchSFTPRemote: remote}
			source.change = func() error { return os.WriteFile(dst, []byte("newer"), 0o600) }
			view.worker.Close()
			view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return source, nil }, nil)
			clickSFTPRow(t, state, view, "notes.txt")
			state.Click(hitSFTPDownload)
			want := "newer"
			if scenario != "new" {
				if view.dialog != sftpDialogDownloadConflict || len(view.transfers) != 0 {
					t.Fatal("expected a choice before any transfer")
				}
				if scenario == "replaced" {
					// Swap in a file with the same size and timestamp while
					// the question about the old one is still open.
					source.change = nil
					want = "new"
					old, err := os.Stat(target)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(target, target+".old"); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(target, []byte(want), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(target, old.ModTime(), old.ModTime()); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "keep both" {
					state.Click(hitSFTPDialogSubmit)
				} else {
					state.Click(hitSFTPDialogReplace)
				}
			}
			waitSFTP(t, state, session, func(v *sftpView) bool {
				return len(v.transfers) == 1 && state.transferConflictView() == v
			})
			if got, err := os.ReadFile(dst); err != nil || string(got) != want {
				t.Fatalf("local change lost: got %q, %v, want %q", got, err, want)
			}
			if !transferSnapshotConflict(view.transfers[0]) {
				t.Fatalf("expected a fresh conflict: %+v", view.transfers[0])
			}
			canvas, texts := paintedTexts(state)
			promptFmt := state.messages.Transfers.ConflictPromptFmt
			if scenario == "edited" || scenario == "replaced" || scenario == "cancel" {
				promptFmt = state.messages.Transfers.ReplaceChangedFmt
			}
			prompt := fmt.Sprintf(promptFmt, filepath.Base(dst))
			if !contains(texts, prompt) || !hasHit(canvas, hitTransferConflictCancel) || !hasHit(canvas, hitTransferConflictReplace) {
				t.Fatalf("expected cancel and replace for %q, got %q", prompt, texts)
			}
			if scenario == "cancel" {
				state.Click(hitTransferConflictCancel)
				if got, err := os.ReadFile(dst); err != nil || string(got) != want || state.transferConflictView() != nil {
					t.Fatalf("canceled conflict: got %q, %v", got, err)
				}
				return
			}
			state.Click(hitTransferConflictReplace)
			waitSFTP(t, state, session, func(v *sftpView) bool {
				return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferCompleted
			})
			if got, err := os.ReadFile(dst); err != nil || string(got) != "hello world" {
				t.Fatalf("confirmed download: got %q, %v", got, err)
			}
			if scenario == "keep both" {
				if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
					t.Fatalf("original: got %q, %v", got, err)
				}
			}
		})
	}
}
