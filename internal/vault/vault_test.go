package vault

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// memoryKeystore is a system store in memory, which a test can take away.
type memoryKeystore struct {
	mu          sync.Mutex
	items       map[[2]string][]byte
	unavailable bool
	denied      bool
	full        bool
	locked      bool
	loads       int
	ifLoads     int
}

func (store *memoryKeystore) Store(service, account string, secret []byte) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.unavailable {
		return ErrKeystoreUnavailable
	}
	if store.denied {
		return ErrKeystoreDenied
	}
	if store.full {
		return ErrKeystoreFull
	}
	if store.items == nil {
		store.items = make(map[[2]string][]byte)
	}
	store.items[[2]string{service, account}] = append([]byte(nil), secret...)
	return nil
}

func (store *memoryKeystore) Load(service, account string) ([]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.loads++
	return store.load(service, account)
}

func (store *memoryKeystore) LoadIfUnlocked(service, account string) ([]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.ifLoads++
	if store.locked {
		return nil, ErrKeystoreLocked
	}
	return store.load(service, account)
}

func (store *memoryKeystore) load(service, account string) ([]byte, error) {
	switch {
	case store.unavailable:
		return nil, ErrKeystoreUnavailable
	case store.denied:
		return nil, ErrKeystoreDenied
	}
	secret, ok := store.items[[2]string{service, account}]
	if !ok {
		return nil, ErrKeystoreNotFound
	}
	return append([]byte(nil), secret...), nil
}

func (store *memoryKeystore) Delete(service, account string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	delete(store.items, [2]string{service, account})
	return nil
}

func (store *memoryKeystore) has() bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	_, ok := store.items[[2]string{KeyService, KeyAccount}]
	return ok
}

func openVault(t *testing.T, keys Keystore) (*Vault, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vault.json")
	vault, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	return vault, path
}

func TestASavedSecretComesBackAfterTheFileIsOpenedAgain(t *testing.T) {
	keys := &memoryKeystore{}
	vault, path := openVault(t, keys)
	if got, found, err := vault.Get("password:tester@host:22"); err != nil || found || got != "" {
		t.Fatalf("an empty vault gave %q, %v, %v", got, found, err)
	}
	if err := vault.Set("password:tester@host:22", "hunter2"); err != nil {
		t.Fatal(err)
	}
	if !keys.has() {
		t.Fatal("the data key was not put in the system's store")
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("vault file mode = %v, %v; want 0600", info, err)
	}
	data, _ := os.ReadFile(path)
	for _, leak := range []string{"hunter2", "tester", "host", "password:"} {
		if strings.Contains(string(data), leak) {
			t.Fatalf("the file shows %q in clear", leak)
		}
	}

	again, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	got, found, err := again.Get("password:tester@host:22")
	if err != nil || !found || got != "hunter2" {
		t.Fatalf("Get = %q, %v, %v", got, found, err)
	}
	if _, found, _ := again.Get("password:other@host:22"); found {
		t.Fatal("found a secret that was never saved")
	}
	if again.Len() != 1 || again.NeedsConversion() {
		t.Fatalf("Len %d, needs conversion %v", again.Len(), again.NeedsConversion())
	}
}

func TestApplyWithCommitFailureRestoresCiphertextWithoutTombstones(t *testing.T) {
	vault, path := openVault(t, &memoryKeystore{})
	stamp := 0
	vault.SetStamper(func() (string, error) { stamp++; return fmt.Sprintf("%04d", stamp), nil })
	if err := vault.Set("remote", "untouched"); err != nil {
		t.Fatal(err)
	}
	before, err := vault.Export()
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("config commit failed")
	if err := vault.ApplyWithCommit([]Change{{Name: "new", Value: "secret"}}, func() error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("commit returned %v", err)
	}
	after, err := vault.Export()
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("vault rollback changed synced records: before=%v after=%v err=%v", before, after, err)
	}
	reopened, err := Open(path, vault.keys)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := reopened.Get("new"); err != nil || found {
		t.Fatalf("new secret remained after rollback: found=%v err=%v", found, err)
	}
}

func TestApplyMissingWithCommitKeepsConcurrentWinner(t *testing.T) {
	vault, _ := openVault(t, &memoryKeystore{})
	if _, found, err := vault.Get("host"); err != nil || found {
		t.Fatal("host must start without a secret")
	}
	if err := vault.Set("host", "other-window"); err != nil {
		t.Fatal(err)
	}
	applied, err := vault.ApplyMissingWithCommit([]Change{{Name: "host", Value: "imported"}}, func(count int) error {
		if count != 0 {
			t.Fatalf("applied %d despite a concurrent winner", count)
		}
		return nil
	})
	if err != nil || applied != 0 {
		t.Fatalf("applied=%d err=%v", applied, err)
	}
	if value, found, err := vault.Get("host"); err != nil || !found || value != "other-window" {
		t.Fatal("concurrent secret was overwritten")
	}
}

func TestSetReplacesAndDeleteForgets(t *testing.T) {
	vault, _ := openVault(t, &memoryKeystore{})
	for _, value := range []string{"one", "two"} {
		if err := vault.Set("a", value); err != nil {
			t.Fatal(err)
		}
	}
	if err := vault.Set("b", "bee"); err != nil {
		t.Fatal(err)
	}
	if vault.Len() != 2 {
		t.Fatalf("Len = %d, want one record per name", vault.Len())
	}
	if got, _, _ := vault.Get("a"); got != "two" {
		t.Fatalf("a = %q", got)
	}
	names, err := vault.Names()
	if err != nil || strings.Join(names, ",") != "a,b" {
		t.Fatalf("Names = %v, %v", names, err)
	}
	if err := vault.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if err := vault.Delete("a"); err != nil {
		t.Fatalf("deleting what is gone: %v", err)
	}
	if _, found, _ := vault.Get("a"); found || vault.Len() != 1 {
		t.Fatal("the secret survived Delete")
	}
	if err := vault.Set("", "x"); err == nil {
		t.Fatal("a nameless secret was saved")
	}
}

func TestApplyChangesAllSecretsOrNone(t *testing.T) {
	vault, _ := openVault(t, &memoryKeystore{})
	if err := vault.Apply([]Change{{Name: "a", Value: "old-a"}, {Name: "b", Value: "old-b"}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	vault.SetStamper(func() (string, error) {
		calls++
		if calls == 2 {
			return "", errors.New("stamp failed")
		}
		return fmt.Sprintf("s%04d", calls), nil
	})
	if err := vault.Apply([]Change{{Name: "a", Value: "new-a"}, {Name: "b", Delete: true}}); err == nil {
		t.Fatal("a batch with a failed second change succeeded")
	}
	if got, found, err := vault.Get("a"); err != nil || !found || got != "old-a" {
		t.Fatalf("a after failed batch = %q, %t, %v", got, found, err)
	}
	if got, found, err := vault.Get("b"); err != nil || !found || got != "old-b" {
		t.Fatalf("b after failed batch = %q, %t, %v", got, found, err)
	}

	stamps := &counter{calls: 10}
	vault.SetStamper(stamps.next)
	if err := vault.Apply([]Change{{Name: "a", Value: "new-a"}, {Name: "b", Delete: true}, {Name: "c", Value: "see"}}); err != nil {
		t.Fatal(err)
	}
	if got, found, _ := vault.Get("a"); !found || got != "new-a" {
		t.Fatalf("a after batch = %q, %t", got, found)
	}
	if _, found, _ := vault.Get("b"); found {
		t.Fatal("b survived batch deletion")
	}
	if got, found, _ := vault.Get("c"); !found || got != "see" {
		t.Fatalf("c after batch = %q, %t", got, found)
	}
}

func TestALostKeyIsReportedAndClearStartsOver(t *testing.T) {
	keys := &memoryKeystore{}
	vault, path := openVault(t, keys)
	if err := vault.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	keys.Delete(KeyService, KeyAccount)
	lost, _ := Open(path, keys)
	if _, _, err := lost.Get("a"); !errors.Is(err, ErrKeyLost) {
		t.Fatalf("Get with the key gone = %v", err)
	}
	if err := lost.Set("b", "bee"); !errors.Is(err, ErrKeyLost) {
		t.Fatalf("Set with the key gone = %v (the old records must not be overwritten silently)", err)
	}
	if err := lost.Clear(); err != nil {
		t.Fatal(err)
	}
	if err := lost.Set("b", "bee"); err != nil {
		t.Fatal(err)
	}
	if got, found, _ := lost.Get("b"); !found || got != "bee" || lost.Len() != 1 {
		t.Fatalf("after Clear: %q, %v, Len %d", got, found, lost.Len())
	}
}

func TestADeniedStoreIsNotMistakenForALostKey(t *testing.T) {
	keys := &memoryKeystore{}
	vault, path := openVault(t, keys)
	if err := vault.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	keys.denied = true
	again, _ := Open(path, keys)
	if _, _, err := again.Get("a"); !errors.Is(err, ErrKeystoreDenied) {
		t.Fatalf("Get with the store refusing = %v", err)
	}
	keys.denied = false
	if got, _, err := again.Get("a"); err != nil || got != "alpha" {
		t.Fatalf("the vault did not recover once the store answered: %q, %v", got, err)
	}
}

func TestPrepareIfUnlockedReportsALockedStoreWithoutAsking(t *testing.T) {
	keys := &memoryKeystore{}
	vault, path := openVault(t, keys)
	if err := vault.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	keys.locked = true
	keys.loads = 0
	again, _ := Open(path, keys)
	if err := again.PrepareIfUnlocked(); !errors.Is(err, ErrKeystoreLocked) {
		t.Fatalf("PrepareIfUnlocked with a locked store = %v", err)
	}
	if keys.loads != 0 || again.KeyLoaded() {
		t.Fatalf("PrepareIfUnlocked asked the unlocking path: loads=%d loaded=%v", keys.loads, again.KeyLoaded())
	}
	keys.locked = false
	if err := again.PrepareIfUnlocked(); err != nil || !again.KeyLoaded() {
		t.Fatalf("PrepareIfUnlocked after unlock = %v, loaded=%v", err, again.KeyLoaded())
	}
	if got, found, err := again.GetIfKeyLoaded("a"); err != nil || !found || got != "alpha" {
		t.Fatalf("GetIfKeyLoaded = %q, %v, %v", got, found, err)
	}
}

func TestFallbackKeystoreReportsALockedSystemStoreWithoutUsingTheFile(t *testing.T) {
	keys := FallbackKeystore{
		System: &memoryKeystore{locked: true},
		File:   FileKeystore{Path: filepath.Join(t.TempDir(), "vault.key")},
	}
	if _, err := keys.LoadIfUnlocked(KeyService, KeyAccount); !errors.Is(err, ErrKeystoreLocked) {
		t.Fatalf("FallbackKeystore.LoadIfUnlocked with a locked store = %v", err)
	}
}

func TestAChangedRecordIsRefusedAndNeverReturnedAsAnotherSecret(t *testing.T) {
	keys := &memoryKeystore{}
	vault, path := openVault(t, keys)
	if err := vault.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	if err := vault.Set("b", "bee"); err != nil {
		t.Fatal(err)
	}
	reopened, _ := Open(path, keys)
	// Swap the sealed parts of the two records: each is bound to its own id.
	reopened.file.Records[0].Data, reopened.file.Records[1].Data = reopened.file.Records[1].Data, reopened.file.Records[0].Data
	for _, name := range []string{"a", "b"} {
		if got, found, err := reopened.Get(name); !errors.Is(err, ErrCorrupt) || found || got != "" {
			t.Fatalf("Get(%q) on swapped records = %q, %v, %v", name, got, found, err)
		}
	}
	other, _ := Open(path, keys)
	other.file.Records[0].Data[len(other.file.Records[0].Data)-1] ^= 1
	if _, err := other.Names(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a flipped bit = %v", err)
	}
}

func TestFilesThatAreNotVaultsAreRefused(t *testing.T) {
	dir := t.TempDir()
	for name, contents := range map[string]string{
		"garbage":     "not json",
		"version":     `{"version": 9, "records": []}`,
		"half":        `{"version": 1, "kdf": {"name":"argon2id","time":1,"memory_kib":64,"threads":1,"salt":"AAAAAAAAAAA="}, "records": []}`,
		"weak kdf":    `{"version": 1, "kdf": {"name":"md5","time":1,"memory_kib":64,"threads":1,"salt":"AAAAAAAAAAA="}, "wrapped_key": "AAAA", "records": []}`,
		"huge memory": `{"version": 1, "kdf": {"name":"argon2id","time":1,"memory_kib":4294967295,"threads":1,"salt":"AAAAAAAAAAA="}, "wrapped_key": "AAAA", "records": []}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path, nil); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: Open = %v, want ErrCorrupt", name, err)
		}
	}
}

// counter is a stamper whose stamps order like time, and counts how often it is asked.
type counter struct{ calls int }

func (c *counter) next() (string, error) {
	c.calls++
	return fmt.Sprintf("s%04d", c.calls), nil
}

func stampedVault(t *testing.T) (*Vault, string, *counter) {
	t.Helper()
	vault, path := openVault(t, &memoryKeystore{})
	stamps := &counter{}
	vault.SetStamper(stamps.next)
	return vault, path, stamps
}

func mustExport(t *testing.T, vault *Vault) []Secret {
	t.Helper()
	secrets, err := vault.Export()
	if err != nil {
		t.Fatal(err)
	}
	return secrets
}

func TestDeleteWithAStamperLeavesATombstone(t *testing.T) {
	vault, _, _ := stampedVault(t)
	vault.Set("a", "alpha")
	vault.Set("b", "bee")
	if err := vault.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if err := vault.Delete("a"); err != nil {
		t.Fatalf("deleting a tombstone: %v", err)
	}
	if err := vault.Delete("never"); err != nil {
		t.Fatalf("deleting what never was: %v", err)
	}
	if _, found, err := vault.Get("a"); found || err != nil {
		t.Fatalf("Get of a deleted secret = %v, %v", found, err)
	}
	names, _ := vault.Names()
	if strings.Join(names, ",") != "b" || vault.Len() != 1 {
		t.Fatalf("Names %v, Len %d", names, vault.Len())
	}
	secrets := mustExport(t, vault)
	if len(secrets) != 2 || secrets[0].Name != "a" || !secrets[0].Deleted || secrets[0].Value != "" || secrets[0].Stamp != "s0003" {
		t.Fatalf("Export = %+v", secrets)
	}
	if secrets[1].Name != "b" || secrets[1].Deleted || secrets[1].Value != "bee" || secrets[1].Stamp != "s0002" {
		t.Fatalf("Export = %+v", secrets)
	}
}

func TestDeleteWithoutAStamperRemovesTheRecord(t *testing.T) {
	vault, _ := openVault(t, &memoryKeystore{})
	vault.Set("a", "alpha")
	if err := vault.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if secrets := mustExport(t, vault); len(secrets) != 0 || len(vault.file.Records) != 0 {
		t.Fatalf("a record is left: %+v", secrets)
	}
}

func TestSettingTheSameValueChangesNothingAndANewOneIsStampedLater(t *testing.T) {
	vault, path, stamps := stampedVault(t)
	vault.Set("a", "alpha")
	before, _ := os.ReadFile(path)
	if err := vault.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) || stamps.calls != 1 {
		t.Fatalf("an unchanged Set rewrote the file or asked for a stamp (%d calls)", stamps.calls)
	}
	vault.Set("a", "alpha two")
	if secrets := mustExport(t, vault); secrets[0].Stamp != "s0002" || secrets[0].Value != "alpha two" {
		t.Fatalf("after a change: %+v", secrets)
	}
	vault.Delete("a")
	if err := vault.Set("a", "alpha two"); err != nil {
		t.Fatal(err)
	}
	got, found, _ := vault.Get("a")
	secrets := mustExport(t, vault)
	if !found || got != "alpha two" || secrets[0].Deleted || secrets[0].Stamp != "s0004" {
		t.Fatalf("a revived secret: %q, %v, %+v", got, found, secrets)
	}
}

func TestMergeTakesTheLaterStampAndIgnoresTheRest(t *testing.T) {
	vault, path, _ := stampedVault(t)
	vault.Set("live", "old")        // s0001
	vault.Set("dead", "old")        // s0002
	vault.Set("same", "mine")       // s0003
	vault.Set("newer-here", "mine") // s0004
	vault.Delete("dead")            // s0005
	vault.Set("revived", "old")     // s0006
	applied, err := vault.Merge([]Secret{
		{Name: "live", Value: "new", Stamp: "s0100"},
		{Name: "live2", Deleted: true, Stamp: "s0100"}, // a tombstone for a name never seen
		{Name: "dead", Value: "back", Stamp: "s0200"},  // live beats older tombstone
		{Name: "same", Value: "theirs", Stamp: "s0003"},
		{Name: "newer-here", Value: "theirs", Stamp: "s0001"},
		{Name: "revived", Stamp: "s0300", Deleted: true, Value: "ignored"}, // tombstone beats older live
		{Name: "", Value: "x", Stamp: "s0999"},
		{Name: "unstamped", Value: "x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Secret{
		{Name: "live", Value: "new", Stamp: "s0100"},
		{Name: "live2", Deleted: true, Stamp: "s0100"},
		{Name: "dead", Value: "back", Stamp: "s0200"},
		{Name: "revived", Deleted: true, Stamp: "s0300"},
	}
	if !reflect.DeepEqual(applied, want) {
		t.Fatalf("applied = %+v", applied)
	}
	for name, value := range map[string]string{"live": "new", "dead": "back", "same": "mine", "newer-here": "mine"} {
		if got, found, _ := vault.Get(name); !found || got != value {
			t.Errorf("%s = %q, %v; want %q", name, got, found, value)
		}
	}
	if _, found, _ := vault.Get("revived"); found {
		t.Error("a tombstone did not beat an older live secret")
	}
	if _, found, _ := vault.Get("unstamped"); found {
		t.Error("an unstamped entry was taken")
	}

	unchanged, _ := os.ReadFile(path)
	if applied, err := vault.Merge([]Secret{{Name: "live", Value: "stale", Stamp: "s0050"}}); err != nil || applied != nil {
		t.Fatalf("a stale merge = %+v, %v", applied, err)
	}
	if again, _ := os.ReadFile(path); !bytes.Equal(unchanged, again) {
		t.Fatal("a merge that accepted nothing rewrote the file")
	}
}

func TestTwoVaultsThatExchangeTheirSecretsConverge(t *testing.T) {
	one, _ := openVault(t, &memoryKeystore{})
	two, _ := openVault(t, &memoryKeystore{})
	clock := &counter{}
	one.SetStamper(clock.next)
	two.SetStamper(clock.next) // one shared clock stands in for a hybrid logical clock
	one.Set("a", "one-a")
	one.Set("b", "one-b")
	two.Set("b", "two-b")
	two.Set("c", "two-c")
	one.Delete("a")
	two.Delete("c")
	two.Set("c", "two-c again")

	fromOne, fromTwo := mustExport(t, one), mustExport(t, two)
	if _, err := one.Merge(fromTwo); err != nil {
		t.Fatal(err)
	}
	if _, err := two.Merge(fromOne); err != nil {
		t.Fatal(err)
	}
	if left, right := mustExport(t, one), mustExport(t, two); !reflect.DeepEqual(left, right) {
		t.Fatalf("the vaults differ:\n%+v\n%+v", left, right)
	}
	if got, _, _ := one.Get("b"); got != "two-b" {
		t.Fatalf("b = %q, want the later write", got)
	}
	if _, found, _ := two.Get("a"); found {
		t.Fatal("the deletion of a did not reach the other vault")
	}
}

func TestExportStampsSecretsSavedBeforeStampsExisted(t *testing.T) {
	vault, path := openVault(t, &memoryKeystore{})
	vault.Set("b", "bee")
	vault.Set("a", "alpha")
	if secrets := mustExport(t, vault); secrets[0].Stamp != "" {
		t.Fatalf("a vault with no stamper stamped %+v", secrets)
	}
	stamps := &counter{}
	vault.SetStamper(stamps.next)
	secrets := mustExport(t, vault)
	if len(secrets) != 2 || secrets[0].Stamp == "" || secrets[1].Stamp == "" || secrets[0].Stamp == secrets[1].Stamp {
		t.Fatalf("Export = %+v", secrets)
	}
	reopened, _ := Open(path, vault.keys)
	reopened.SetStamper(stamps.next)
	if again := mustExport(t, reopened); !reflect.DeepEqual(again, secrets) || stamps.calls != 2 {
		t.Fatalf("the stamps were not kept: %+v after %d calls", again, stamps.calls)
	}
}

func TestWriteRefusesAFileItCouldNotReadBack(t *testing.T) {
	vault, path := openVault(t, &memoryKeystore{})
	if err := vault.Set("keep", "value"); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	err = vault.Set("huge", strings.Repeat("x", maxFileSize))
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Set of a value that overflows the file = %v, want ErrTooLarge", err)
	}
	if _, found, err := vault.Get("huge"); err != nil || found {
		t.Fatalf("the refused secret was kept: found=%v err=%v", found, err)
	}
	if got, found, err := vault.Get("keep"); err != nil || !found || got != "value" {
		t.Fatalf("the refused write changed what was saved: %q found=%v err=%v", got, found, err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() {
		t.Fatalf("the refused write changed the file: %d then %d bytes", before.Size(), after.Size())
	}
	if _, err := Open(path, vault.keys); err != nil {
		t.Fatalf("the file a refused write left does not open: %v", err)
	}
}

func TestMergeRefusesAWholeMergeThatWouldNotFit(t *testing.T) {
	vault, path := openVault(t, &memoryKeystore{})
	vault.SetStamper(func() (string, error) { return "s0001", nil })
	if err := vault.Set("keep", "value"); err != nil {
		t.Fatal(err)
	}
	_, err := vault.Merge([]Secret{{Name: "huge", Value: strings.Repeat("x", maxFileSize), Stamp: "s0002"}})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Merge that overflows the file = %v, want ErrTooLarge", err)
	}
	secrets := mustExport(t, vault)
	if len(secrets) != 1 || secrets[0].Name != "keep" {
		t.Fatalf("a refused merge changed the vault: %+v", secrets)
	}
	if _, err := Open(path, vault.keys); err != nil {
		t.Fatalf("the file a refused merge left does not open: %v", err)
	}
}

func TestRecordCountsAreNotALimit(t *testing.T) {
	vault, path := openVault(t, &memoryKeystore{})
	if err := vault.Set("first", "value"); err != nil {
		t.Fatal(err)
	}
	// A vault this size is about a third of what maxFileSize holds, so it fits;
	// its live secrets and its tombstones are both past the counts that used to
	// refuse a save.
	records := append([]record(nil), vault.file.Records...)
	for i := 0; i < 4500; i++ {
		live := plainRecord{Name: fmt.Sprintf("host:%d:password", i), Value: "pw", Stamp: "s0001"}
		sealed, err := seal(vault.key, live)
		if err != nil {
			t.Fatal(err)
		}
		tomb := plainRecord{Name: fmt.Sprintf("host:old-%d:password", i), Deleted: true, Stamp: "s0001"}
		gravestone, err := seal(vault.key, tomb)
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, sealed, gravestone)
	}
	if err := vault.write(records); err != nil {
		t.Fatal(err)
	}
	if err := vault.Set("one-more", "pw"); err != nil {
		t.Fatalf("a vault with %d records refused another secret: %v", len(records), err)
	}
	reopened, err := Open(path, vault.keys)
	if err != nil {
		t.Fatalf("the file with %d records does not open: %v", len(records), err)
	}
	if got, found, err := reopened.Get("one-more"); err != nil || !found || got != "pw" {
		t.Fatalf("the secret saved last = %q found=%v err=%v", got, found, err)
	}
}

func TestPruneDropsOnlyOldTombstones(t *testing.T) {
	vault, _, _ := stampedVault(t)
	vault.Set("a", "alpha") // s0001
	vault.Set("b", "bee")   // s0002
	vault.Set("c", "sea")   // s0003
	vault.Delete("a")       // s0004
	vault.Delete("b")       // s0005
	if pruned, err := vault.Prune("s0001"); err != nil || pruned != 0 {
		t.Fatalf("Prune before any tombstone = %d, %v", pruned, err)
	}
	if pruned, err := vault.Prune("s0005"); err != nil || pruned != 1 {
		t.Fatalf("Prune = %d, %v", pruned, err)
	}
	secrets := mustExport(t, vault)
	if len(secrets) != 2 || secrets[0].Name != "b" || !secrets[0].Deleted || secrets[1].Name != "c" || secrets[1].Deleted {
		t.Fatalf("after Prune: %+v", secrets)
	}
}

func FuzzOpenNeverPanicsOnAnyFile(f *testing.F) {
	f.Add([]byte(`{"version":1,"records":[]}`))
	f.Add([]byte(`{"version":1,"kdf":{"name":"argon2id","time":1,"memory_kib":64,"threads":1,"salt":"AAAAAAAAAAA="},"wrapped_key":"AAAA","records":[{"id":"AA==","data":"AA=="}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "vault.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		vault, err := Open(path, &memoryKeystore{})
		if err != nil {
			return
		}
		_ = vault.ConvertLegacy("password")
		vault.Names()
		vault.Get("a")
	})
}

// legacyVault writes a vault the way a version with a master password did: the
// data key wrapped by a key derived from the password, and no key in any store.
func legacyVault(t *testing.T, password string, secrets map[string]string) string {
	t.Helper()
	key := bytes.Repeat([]byte{7}, keySize)
	params := kdfParams{Name: "argon2id", Time: 1, MemoryKiB: 64, Threads: 1, Salt: bytes.Repeat([]byte{3}, 16)}
	kek := deriveKey(password, &params)
	gcm, err := newGCM(kek)
	if err != nil {
		t.Fatal(err)
	}
	nonce := bytes.Repeat([]byte{9}, gcm.NonceSize())
	file := fileData{Version: fileVersion, KDF: &params, WrappedKey: gcm.Seal(nonce, nonce, key, []byte(wrapAssociated))}
	for name, value := range secrets {
		sealed, err := seal(key, plainRecord{Name: name, Value: value, Stamp: "s1"})
		if err != nil {
			t.Fatal(err)
		}
		file.Records = append(file.Records, sealed)
	}
	path := filepath.Join(t.TempDir(), "vault.json")
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAVaultKeptByAMasterPasswordIsConvertedOnceAndThenNeedsNoPassword(t *testing.T) {
	path := legacyVault(t, "correct horse", map[string]string{"password:ops@host:22": "hunter2", "aikey:x": "sk-1"})
	keys := &memoryKeystore{}
	vault, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if !vault.NeedsConversion() {
		t.Fatal("a vault kept by a password does not say so")
	}
	if _, _, err := vault.Get("aikey:x"); !errors.Is(err, ErrNeedsConversion) {
		t.Fatalf("Get before converting = %v", err)
	}
	if err := vault.Set("b", "x"); !errors.Is(err, ErrNeedsConversion) {
		t.Fatalf("Set before converting = %v", err)
	}
	if err := vault.ConvertLegacy("wrong horse"); !errors.Is(err, ErrWrongPassword) || !vault.NeedsConversion() || keys.has() {
		t.Fatalf("a wrong password converted the vault: %v", err)
	}

	if err := vault.ConvertLegacy("correct horse"); err != nil {
		t.Fatal(err)
	}
	if got, found, err := vault.Get("password:ops@host:22"); err != nil || !found || got != "hunter2" {
		t.Fatalf("after converting = %q, %v, %v", got, found, err)
	}
	reopened, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.NeedsConversion() {
		t.Fatal("the file is still kept by the password")
	}
	if got, found, err := reopened.Get("aikey:x"); err != nil || !found || got != "sk-1" {
		t.Fatalf("a fresh start reads %q, %v, %v", got, found, err)
	}
}

func TestAConversionThatCannotKeepTheKeyLeavesTheVaultAsItWas(t *testing.T) {
	path := legacyVault(t, "correct horse", map[string]string{"a": "alpha"})
	before, _ := os.ReadFile(path)
	vault, _ := Open(path, &memoryKeystore{denied: true})
	if err := vault.ConvertLegacy("correct horse"); !errors.Is(err, ErrKeystoreDenied) {
		t.Fatalf("ConvertLegacy with the store refusing = %v", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) || !vault.NeedsConversion() {
		t.Fatal("a failed conversion changed the vault")
	}
}

func TestAKeyFileHoldsTheKeyForASystemWithoutAStore(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "vault.key")
	vaultPath := filepath.Join(dir, "vault.json")
	keys := FallbackKeystore{System: &memoryKeystore{unavailable: true}, File: FileKeystore{Path: keyPath}}
	vault, err := Open(vaultPath, keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := vault.Set("a", "alpha"); err != nil {
		t.Fatalf("Set without a system store = %v", err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("key file = %v, %v", info, err)
		}
	}
	again, err := Open(vaultPath, FallbackKeystore{System: &memoryKeystore{unavailable: true}, File: FileKeystore{Path: keyPath}})
	if err != nil {
		t.Fatal(err)
	}
	if got, found, err := again.Get("a"); err != nil || !found || got != "alpha" {
		t.Fatalf("after a restart = %q, %v, %v", got, found, err)
	}

	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	lost, _ := Open(vaultPath, FallbackKeystore{System: &memoryKeystore{unavailable: true}, File: FileKeystore{Path: keyPath}})
	if _, _, err := lost.Get("a"); !errors.Is(err, ErrKeyLost) {
		t.Fatalf("with the key file gone = %v", err)
	}
}

func TestTheSystemStoreComesFirstAndARefusalIsNeverAnsweredWithAFile(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "vault.key")
	system := &memoryKeystore{}
	keys := FallbackKeystore{System: system, File: FileKeystore{Path: keyPath}}
	vault, _ := Open(filepath.Join(dir, "vault.json"), keys)
	if err := vault.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) || !system.has() {
		t.Fatal("a key was written to a file although the system has a store")
	}

	system.denied = true
	other, _ := Open(filepath.Join(dir, "other.json"), keys)
	if err := other.Set("a", "alpha"); !errors.Is(err, ErrKeystoreDenied) {
		t.Fatalf("Set with the store refusing = %v", err)
	}
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refusal was answered by a key file")
	}
}

// xorSealer stands in for the system's user-bound sealing: what it writes is not
// the key, and only it opens it again.
type xorSealer struct{}

func (xorSealer) Seal(data []byte) ([]byte, error) { return xorSealed(data), nil }
func (xorSealer) Open(sealed []byte) ([]byte, error) {
	return xorSealed(sealed), nil
}

func xorSealed(data []byte) []byte {
	out := make([]byte, len(data))
	for i, b := range data {
		out[i] = b ^ 0x5a
	}
	return out
}

// Issue #2258: a Credential Manager filled by other programs refuses even a
// 32-byte key. The key then goes to the sealed overflow file, never to the plain
// one, and opens again after a restart; without an overflow the full store is
// reported.
func TestAFullSystemStoreSendsTheKeyToTheSealedFile(t *testing.T) {
	dir := t.TempDir()
	plainPath, sealedPath := filepath.Join(dir, "vault.key"), filepath.Join(dir, "vault.key.protected")
	vaultPath := filepath.Join(dir, "vault.json")
	keys := FallbackKeystore{
		System:   &memoryKeystore{full: true},
		Overflow: SealedFileKeystore{Path: sealedPath, Sealer: xorSealer{}},
		File:     FileKeystore{Path: plainPath},
	}
	vault, err := Open(vaultPath, keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := vault.Set("a", "alpha"); err != nil {
		t.Fatalf("Set with the system store full = %v", err)
	}
	if _, err := os.Stat(plainPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a full store was answered with the plain key file")
	}
	key, err := keys.Load(KeyService, KeyAccount)
	if err != nil || len(key) != keySize {
		t.Fatalf("the sealed file holds %d bytes, %v", len(key), err)
	}
	if data, _ := os.ReadFile(sealedPath); bytes.Contains(data, []byte(hex.EncodeToString(key))) {
		t.Fatal("the overflow file holds the key unsealed")
	}
	again, err := Open(vaultPath, keys)
	if err != nil {
		t.Fatal(err)
	}
	if got, found, err := again.Get("a"); err != nil || !found || got != "alpha" {
		t.Fatalf("after a restart = %q, %v, %v", got, found, err)
	}

	without := FallbackKeystore{System: &memoryKeystore{full: true}, File: FileKeystore{Path: filepath.Join(dir, "other.key")}}
	other, _ := Open(filepath.Join(dir, "other.json"), without)
	if err := other.Set("a", "alpha"); !errors.Is(err, ErrKeystoreFull) {
		t.Fatalf("Set with a full store and no overflow = %v", err)
	}
}

func TestAPortableKeyFileTravelsWithTheVault(t *testing.T) {
	dir := t.TempDir()
	vault, _ := Open(filepath.Join(dir, "vault.json"), FileKeystore{Path: filepath.Join(dir, "vault.key")})
	if err := vault.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	moved := t.TempDir()
	for _, name := range []string{"vault.json", "vault.key"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(moved, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	elsewhere, err := Open(filepath.Join(moved, "vault.json"), FileKeystore{Path: filepath.Join(moved, "vault.key")})
	if err != nil {
		t.Fatal(err)
	}
	if got, found, err := elsewhere.Get("a"); err != nil || !found || got != "alpha" {
		t.Fatalf("on another computer = %q, %v, %v", got, found, err)
	}
}

func TestRevisionTracksOnlyTheLiveEncryptedRecord(t *testing.T) {
	v, _ := openVault(t, &memoryKeystore{})
	revision := func(name string) [32]byte {
		t.Helper()
		got, err := v.Revision(name)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	absent := revision("first")
	for _, name := range []string{"first", "second"} {
		if err := v.Set(name, "same"); err != nil {
			t.Fatal(err)
		}
	}
	first := revision("first")
	if first == absent || first == revision("second") {
		t.Fatal("independent secrets must have distinct revisions")
	}
	if err := v.Set("first", "same"); err != nil {
		t.Fatal(err)
	}
	if first != revision("first") {
		t.Fatal("unchanged record got a new revision")
	}
	if err := v.Set("first", "changed"); err != nil {
		t.Fatal(err)
	}
	if first == revision("first") {
		t.Fatal("changed record kept the same revision")
	}
	v.SetStamper(func() (string, error) { return "2", nil })
	if err := v.Delete("first"); err != nil {
		t.Fatal(err)
	}
	if revision("first") != absent {
		t.Fatal("tombstone counted as a saved secret")
	}
}

// Consuming a copy is durable independently of the copied secret's lifetime.
func TestCopyOnceSurvivesTargetDeletionAndReopen(t *testing.T) {
	keys := &memoryKeystore{}
	v, path := openVault(t, keys)
	if err := v.Set("source", "original"); err != nil {
		t.Fatal(err)
	}
	if err := v.CopyOnce("source", "alice", "receipt", ""); err != nil {
		t.Fatal(err)
	}
	if got, found, err := v.Get("alice"); err != nil || !found || got != "original" {
		t.Fatalf("first copy = %q, %v, %v", got, found, err)
	}
	if err := v.Delete("alice"); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"alice", "bob"} {
		if err := again.CopyOnce("source", target, "receipt", ""); err != nil {
			t.Fatal(err)
		}
		if _, found, err := again.Get(target); err != nil || found {
			t.Fatalf("copy recreated %s: found=%v err=%v", target, found, err)
		}
	}
	if got, found, err := again.Get("source"); err != nil || !found || got != "original" {
		t.Fatalf("source = %q, %v, %v", got, found, err)
	}
}

func TestCopyOnceConcurrentClaimHasOneWinner(t *testing.T) {
	v, _ := openVault(t, &memoryKeystore{})
	if err := v.Set("source", "original"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, target := range []string{"alice", "bob"} {
		wg.Go(func() {
			if err := v.CopyOnce("source", target, "receipt", ""); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	count := 0
	for _, target := range []string{"alice", "bob"} {
		if _, found, err := v.Get(target); err != nil {
			t.Fatal(err)
		} else if found {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("copied to %d accounts, want one", count)
	}
}

func TestCopyOncePreservesExistingTargetAndCommitsAtomically(t *testing.T) {
	v, _ := openVault(t, &memoryKeystore{})
	if err := v.Apply([]Change{{Name: "source", Value: "original"}, {Name: "alice", Value: "saved"}}); err != nil {
		t.Fatal(err)
	}
	if err := v.CopyOnce("source", "alice", "receipt", ""); err != nil {
		t.Fatal(err)
	}
	if got, _, err := v.Get("alice"); err != nil || got != "saved" {
		t.Fatalf("existing target = %q, %v", got, err)
	}
	if err := v.CopyOnce("source", "bob", "receipt", ""); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := v.Get("bob"); found {
		t.Fatal("existing target did not consume receipt")
	}
	calls := 0
	v.SetStamper(func() (string, error) {
		calls++
		if calls == 2 {
			return "", errors.New("stamp failed")
		}
		return "one", nil
	})
	if err := v.CopyOnce("source", "carol", "other-receipt", ""); err == nil {
		t.Fatal("copy succeeded after failed second write")
	}
	for _, name := range []string{"carol", "other-receipt"} {
		if _, found, _ := v.Get(name); found {
			t.Fatalf("partial copy left %s", name)
		}
	}
}

func TestStaleVaultWriteAndRollbackRefuseToOverwriteNewerFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.json")
	keys := FileKeystore{Path: filepath.Join(dir, "vault.key")}

	vaultA, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := vaultA.Set("webdav:password", "pass-one"); err != nil {
		t.Fatal(err)
	}

	vaultB, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, err := vaultB.Get("webdav:password"); err != nil || !ok || got != "pass-one" {
		t.Fatalf("vaultB initial = %q ok=%v err=%v", got, ok, err)
	}

	// Session A updates the credential on disk.
	if err := vaultA.Set("webdav:password", "pass-two"); err != nil {
		t.Fatal(err)
	}

	// Stale vault B must fail on Set, ApplyWithCommit, Merge, and restamping Export without touching disk.
	if err := vaultB.Set("outbound-proxy:password", "proxy-secret"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale Set error = %v, want ErrConflict", err)
	}
	commitRan := false
	if err := vaultB.ApplyWithCommit([]Change{{Name: "webdav:password", Value: "pass-b"}}, func() error {
		commitRan = true
		return nil
	}); !errors.Is(err, ErrConflict) || commitRan {
		t.Fatalf("stale ApplyWithCommit = %v commitRan=%v, want ErrConflict without commit", err, commitRan)
	}
	if _, err := vaultB.Merge([]Secret{{Name: "remote:secret", Value: "val", Stamp: "9999"}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale Merge error = %v, want ErrConflict", err)
	}
	vaultB.SetStamper(func() (string, error) { return "0001", nil })
	if _, err := vaultB.Export(); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale Export restamp error = %v, want ErrConflict", err)
	}

	reopened, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, err := reopened.Get("webdav:password"); err != nil || !ok || got != "pass-two" {
		t.Fatalf("reopened after stale writes = %q ok=%v err=%v, want pass-two", got, ok, err)
	}
	if _, ok, err := reopened.Get("outbound-proxy:password"); err != nil || ok {
		t.Fatalf("stale proxy write leaked: ok=%v err=%v", ok, err)
	}

	// Rollback guard: if another instance writes during ApplyWithCommit's commit(),
	// rollback must refuse with ErrRollbackFailed + ErrConflict rather than clobbering the peer.
	vaultC, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	commitBoom := errors.New("config conflict")
	err = vaultC.ApplyWithCommit([]Change{{Name: "webdav:password", Value: "pass-c"}}, func() error {
		vaultD, openErr := Open(path, keys)
		if openErr != nil {
			return openErr
		}
		if setErr := vaultD.Set("webdav:password", "pass-three"); setErr != nil {
			return setErr
		}
		return commitBoom
	})
	if !errors.Is(err, commitBoom) || !errors.Is(err, ErrRollbackFailed) || !errors.Is(err, ErrConflict) {
		t.Fatalf("interleaved rollback error = %v, want commitBoom + ErrRollbackFailed + ErrConflict", err)
	}
	afterRollback, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, err := afterRollback.Get("webdav:password"); err != nil || !ok || got != "pass-three" {
		t.Fatalf("after guarded rollback = %q ok=%v err=%v, want pass-three", got, ok, err)
	}

	// No-op ApplyWithCommit must not write on rollback when commit fails.
	noopErr := errors.New("noop commit failed")
	if err := afterRollback.ApplyWithCommit([]Change{{Name: "webdav:password", Value: "pass-three"}}, func() error {
		return noopErr
	}); !errors.Is(err, noopErr) || errors.Is(err, ErrRollbackFailed) {
		t.Fatalf("no-op ApplyWithCommit error = %v, want only noopErr", err)
	}
}

func TestEmptyVaultConcurrentFirstKeyCreationDoesNotClobberWinner(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.json")
	keys := FileKeystore{Path: filepath.Join(dir, "vault.key")}

	vaultA, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	vaultB, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := vaultA.Set("a", "winner"); err != nil {
		t.Fatal(err)
	}
	if err := vaultB.Set("b", "loser"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second empty vault Set error = %v, want ErrConflict", err)
	}
	reopened, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, err := reopened.Get("a"); err != nil || !ok || got != "winner" {
		t.Fatalf("reopened winner = %q ok=%v err=%v, want winner", got, ok, err)
	}
}

func TestConvertLegacyConflictPreservesPeersNewKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.json")
	keys := FileKeystore{Path: filepath.Join(dir, "vault.key")}

	seed, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.Set("legacy", "old-secret"); err != nil {
		t.Fatal(err)
	}
	if err := seed.LegacyForTests("master-password"); err != nil {
		t.Fatal(err)
	}

	vaultA, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	vaultB, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}

	// Peer A clears the legacy vault and saves a brand-new secret under a fresh key.
	if err := vaultA.Clear(); err != nil {
		t.Fatal(err)
	}
	if err := vaultA.Set("fresh", "new-secret"); err != nil {
		t.Fatal(err)
	}
	keyBefore, err := os.ReadFile(keys.Path)
	if err != nil {
		t.Fatal(err)
	}

	// Stale vault B's ConvertLegacy must fail with ErrConflict without touching A's key or vault.
	if err := vaultB.ConvertLegacy("master-password"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale ConvertLegacy error = %v, want ErrConflict", err)
	}
	keyAfter, err := os.ReadFile(keys.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(keyBefore, keyAfter) {
		t.Fatal("stale ConvertLegacy overwrote peer's vault.key")
	}
	reopened, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, err := reopened.Get("fresh"); err != nil || !ok || got != "new-secret" {
		t.Fatalf("reopened after stale ConvertLegacy = %q ok=%v err=%v, want new-secret", got, ok, err)
	}

	// Clearing without saving a new record yet must also reject ConvertLegacy and leave no resurrected key file.
	dir2 := t.TempDir()
	path2 := filepath.Join(dir2, "vault.json")
	keys2 := FileKeystore{Path: filepath.Join(dir2, "vault.key")}
	seed2, err := Open(path2, keys2)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed2.Set("legacy", "old-secret"); err != nil {
		t.Fatal(err)
	}
	if err := seed2.LegacyForTests("master-password"); err != nil {
		t.Fatal(err)
	}
	clearA, err := Open(path2, keys2)
	if err != nil {
		t.Fatal(err)
	}
	staleB, err := Open(path2, keys2)
	if err != nil {
		t.Fatal(err)
	}
	if err := clearA.Clear(); err != nil {
		t.Fatal(err)
	}
	if err := staleB.ConvertLegacy("master-password"); !errors.Is(err, ErrConflict) {
		t.Fatalf("ConvertLegacy after Clear-only = %v, want ErrConflict", err)
	}
	if _, err := os.Stat(keys2.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ConvertLegacy after Clear-only left vault.key behind: err=%v", err)
	}
}

func TestStaleApplyRefusesBeforeInvokingStamper(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.json")
	keys := FileKeystore{Path: filepath.Join(dir, "vault.key")}

	vaultA, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := vaultA.Set("k", "v1"); err != nil {
		t.Fatal(err)
	}
	vaultB, err := Open(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := vaultA.Set("k", "v2"); err != nil {
		t.Fatal(err)
	}
	stampCalls := 0
	vaultB.SetStamper(func() (string, error) {
		stampCalls++
		return "0001", nil
	})
	if err := vaultB.Set("other", "val"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale Set error = %v, want ErrConflict", err)
	}
	if stampCalls != 0 {
		t.Fatalf("stale Set invoked stamper %d times, want 0", stampCalls)
	}
}

func TestClearInvalidatesStaleEmptyVaultWritesAndRollback(t *testing.T) {
	t.Run("set-after-peer-clear-and-recreate-empty", func(t *testing.T) {
		for _, recreateEmpty := range []bool{false, true} {
			dir := t.TempDir()
			path := filepath.Join(dir, "vault.json")
			keys := FileKeystore{Path: filepath.Join(dir, "vault.key")}

			vaultB, err := Open(path, keys)
			if err != nil {
				t.Fatal(err)
			}
			if err := vaultB.Set("k", "v1"); err != nil {
				t.Fatal(err)
			}
			if err := vaultB.Delete("k"); err != nil {
				t.Fatal(err)
			}

			vaultA, err := Open(path, keys)
			if err != nil {
				t.Fatal(err)
			}
			if err := vaultA.Clear(); err != nil {
				t.Fatal(err)
			}
			if recreateEmpty {
				if err := vaultA.Set("k2", "v2"); err != nil {
					t.Fatal(err)
				}
				if err := vaultA.Delete("k2"); err != nil {
					t.Fatal(err)
				}
			}

			if err := vaultB.Set("stale", "bad"); !errors.Is(err, ErrConflict) {
				t.Fatalf("recreateEmpty=%v: stale Set after peer Clear = %v, want ErrConflict", recreateEmpty, err)
			}
			reopened, err := Open(path, keys)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := reopened.Names(); err != nil {
				t.Fatalf("recreateEmpty=%v: reopened vault damaged after stale Set: %v", recreateEmpty, err)
			}
		}
	})

	t.Run("rollback-after-peer-clear-during-delete-last-record", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "vault.json")
		keys := FileKeystore{Path: filepath.Join(dir, "vault.key")}

		vaultB, err := Open(path, keys)
		if err != nil {
			t.Fatal(err)
		}
		if err := vaultB.Set("only", "val"); err != nil {
			t.Fatal(err)
		}
		abortErr := errors.New("abort")
		err = vaultB.ApplyWithCommit([]Change{{Name: "only", Delete: true}}, func() error {
			vaultA, openErr := Open(path, keys)
			if openErr != nil {
				return openErr
			}
			if clearErr := vaultA.Clear(); clearErr != nil {
				return clearErr
			}
			return abortErr
		})
		if !errors.Is(err, abortErr) || !errors.Is(err, ErrRollbackFailed) || !errors.Is(err, ErrConflict) {
			t.Fatalf("delete-last rollback after Clear = %v, want abort + ErrRollbackFailed + ErrConflict", err)
		}
		reopened, err := Open(path, keys)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Len() != 0 {
			t.Fatalf("reopened Len after peer Clear = %d, want 0", reopened.Len())
		}
		if _, err := reopened.Names(); err != nil {
			t.Fatalf("reopened Names after guarded rollback = %v", err)
		}
	})
}
