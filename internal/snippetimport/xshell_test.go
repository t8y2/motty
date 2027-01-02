package snippetimport

import (
	"archive/zip"
	"bytes"
	"errors"
	"testing"
	"unicode/utf16"
)

func xshellUTF16LE(text string) []byte {
	units := utf16.Encode([]rune(text))
	out := []byte{0xff, 0xfe}
	for _, unit := range units {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return out
}

func xshellZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, data := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestParseXshellArchiveKeepsHierarchyAndRunSettings(t *testing.T) {
	ops := xshellUTF16LE("[Info]\r\n" +
		"Version=8.2\r\n" +
		"Count=4\r\n" +
		"\r\n" +
		"[QuickButton]\r\n" +
		"Button_0_Name=List files\r\n" +
		"Button_0_Type=1\r\n" +
		"Button_0_Icon=1\r\n" +
		"Button_0_Dest=0\r\n" +
		"Button_0_Action=ls -l\\r\\n\r\n" +
		"Button_0_Desc=show files\r\n" +
		"Button_0_ColorType=2\r\n" +
		"Button_0_CustomColor=-1\r\n" +
		"Button_1_Name=Literal escapes\r\n" +
		"Button_1_Type=1\r\n" +
		"Button_1_Action=echo \\\\r \\\\n\r\n" +
		"Button_2_Name=Menu\r\n" +
		"Button_2_Type=0\r\n" +
		"Button_2_Action=Copy\r\n" +
		"Button_3_Name=Run script\r\n" +
		"Button_3_Type=2\r\n" +
		"Button_3_Action=C:\\x.sh\r\n" +
		"Button_3_Param=arg\r\n")
	database := xshellUTF16LE("[Info]\r\n" +
		"Version=8.2\r\n" +
		"Count=2\r\n" +
		"[QuickButton]\r\n" +
		"Button_10_Name=Query\r\n" +
		"Button_10_Type=1\r\n" +
		"Button_10_Action=select 1;\\r\\n\r\n" +
		"Button_2_Name=Localtime\r\n" +
		"Button_2_Type=1\r\n" +
		"Button_2_Action=date\r\n")
	archive := xshellZip(t, map[string][]byte{
		"/Ops/":                      nil,
		"/Ops/commands.qbl":          ops,
		"/Ops/Database/commands.qbl": database,
		"/Ops/folder.cnf":            []byte("[State]\r\nExpanded=1\r\n"),
		"/../escape/commands.qbl":    []byte("[Info]\r\nVersion=8.2\r\nCount=1\r\n[QuickButton]\r\nButton_0_Name=Bad\r\nButton_0_Type=1\r\nButton_0_Action=bad\r\n"),
	})
	result, err := ParseXshell(archive)
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped != 2 {
		t.Fatalf("skipped = %d, want 2 unsupported actions", result.Skipped)
	}
	if len(result.Entries) != 4 {
		t.Fatalf("entries = %+v, want 4", result.Entries)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	if got := byName["List files"]; got.Group != "Ops" || got.Command != "ls -l" || !got.Run {
		t.Fatalf("List files = %+v", got)
	}
	if got := byName["Literal escapes"]; got.Group != "Ops" || got.Command != `echo \r \n` || got.Run {
		t.Fatalf("Literal escapes = %+v", got)
	}
	if got := byName["Query"]; got.Group != "Ops/Database" || got.Command != "select 1;" || !got.Run {
		t.Fatalf("Query = %+v", got)
	}
	if got := byName["Localtime"]; got.Group != "Ops/Database" || got.Command != "date" || got.Run {
		t.Fatalf("Localtime = %+v", got)
	}
}

func TestParseXshellQblReadsOlderFormats(t *testing.T) {
	oldButton := xshellUTF16LE("[Info]\r\n" +
		"Version=6.0\r\n" +
		"Count=4\r\n" +
		"[QuickButton]\r\n" +
		"Button_0=Show files\\n[1]ls -l\r\n" +
		"Button_1=Legacy line\\n[1,3]echo hi\\npwd\r\n" +
		"Button_2=Run now\\n[1]pwd\\n\r\n" +
		"Button_3=Menu action\\n[0]Copy\r\n")
	result, err := ParseXshell(oldButton)
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped != 1 || len(result.Entries) != 3 {
		t.Fatalf("old Button format: %d entries, %d skipped", len(result.Entries), result.Skipped)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	if got := byName["Show files"]; got.Command != "ls -l" || got.Run {
		t.Fatalf("Show files = %+v", got)
	}
	if got := byName["Legacy line"]; got.Command != "echo hi\r\npwd" || got.Run {
		t.Fatalf("Legacy line = %+v", got)
	}
	if got := byName["Run now"]; got.Command != "pwd" || !got.Run {
		t.Fatalf("Run now = %+v", got)
	}

	legacy := xshellUTF16LE("[Info]\r\n" +
		"Version=5.0\r\n" +
		"Count=3\r\n" +
		"[QuickButton]\r\n" +
		"Type_0=0\r\n" +
		"Label_0=Host\r\n" +
		"Text_0=echo $(HOST_NAME)\r\n" +
		"CR_0=1\r\n" +
		"Type_1=0\r\n" +
		"Label_1=No enter\r\n" +
		"Text_1=uptime\r\n" +
		"CR_1=0\r\n" +
		"Type_2=3\r\n" +
		"Label_2=Script\r\n" +
		"ScriptFile_2=C:\\x.sh\r\n")
	result, err = ParseXshell(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped != 1 || len(result.Entries) != 2 {
		t.Fatalf("Xshell 5 format: %d entries, %d skipped", len(result.Entries), result.Skipped)
	}
	if got := result.Entries[0]; got.Name != "Host" || got.Command != "echo %HOSTNAME" || !got.Run || got.Group != "" {
		t.Fatalf("Host = %+v", got)
	}
	if got := result.Entries[1]; got.Name != "No enter" || got.Command != "uptime" || got.Run {
		t.Fatalf("No enter = %+v", got)
	}
}

func TestParseXshellRejectsUnrelatedData(t *testing.T) {
	cases := map[string][]byte{
		"plain text":        []byte("ls -l\nuptime\n"),
		"utf16 without qbl": xshellUTF16LE("[Other]\nVersion=8.2\n"),
		"missing version":   xshellUTF16LE("[Info]\n[QuickButton]\n"),
		"empty archive":     xshellZip(t, map[string][]byte{"readme.txt": []byte("hello")}),
		"broken archive":    append([]byte("PK\x03\x04"), []byte("not a zip")...),
	}
	for name, data := range cases {
		if _, err := ParseXshell(data); !errors.Is(err, ErrUnrecognized) {
			t.Fatalf("%s: err = %v, want ErrUnrecognized", name, err)
		}
	}
	if _, err := ParseXshell(nil); !errors.Is(err, ErrUnrecognized) {
		t.Fatalf("nil: err = %v, want ErrUnrecognized", err)
	}
}

func TestParseXshellPre75LiteralBackslashEscapes(t *testing.T) {
	oldButton := xshellUTF16LE("[Info]\r\n" +
		"Version=6.0\r\n" +
		"Count=6\r\n" +
		"[QuickButton]\r\n" +
		"Button_0=Lit\\n[1]echo \\\\n\r\n" +
		"Button_1=Lit then run\\n[1]echo \\\\n\\n\r\n" +
		"Button_2=Lit r then run\\n[1]echo \\\\r\\n\r\n" +
		"Button_3=Both lit\\n[1]echo \\\\r \\\\n\r\n" +
		"Button_4=Adjacent lit\\n[1]echo \\\\r\\\\n\r\n" +
		"Button_5=Lit r then crlf\\n[1]echo \\\\r\\r\\n\r\n")
	result, err := ParseXshell(oldButton)
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped != 0 || len(result.Entries) != 6 {
		t.Fatalf("old Button format: %d entries, %d skipped", len(result.Entries), result.Skipped)
	}
	want := []Entry{
		{Name: "Lit", Command: `echo \n`, Run: false},
		{Name: "Lit then run", Command: `echo \n`, Run: true},
		{Name: "Lit r then run", Command: `echo \r`, Run: true},
		{Name: "Both lit", Command: `echo \r \n`, Run: false},
		{Name: "Adjacent lit", Command: `echo \r\n`, Run: false},
		{Name: "Lit r then crlf", Command: `echo \r`, Run: true},
	}
	for i, w := range want {
		if got := result.Entries[i]; got != w {
			t.Fatalf("entry %d = %+v, want %+v", i, got, w)
		}
	}

	legacy := xshellUTF16LE("[Info]\r\n" +
		"Version=5.0\r\n" +
		"Count=1\r\n" +
		"[QuickButton]\r\n" +
		"Type_0=0\r\n" +
		"Label_0=Lit5\r\n" +
		"Text_0=echo \\\\n\r\n" +
		"CR_0=0\r\n")
	result, err = ParseXshell(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0] != (Entry{Name: "Lit5", Command: `echo \n`, Run: false}) {
		t.Fatalf("Xshell 5 literal = %+v", result.Entries)
	}

	modern := xshellUTF16LE("[Info]\r\n" +
		"Version=8.2\r\n" +
		"Count=1\r\n" +
		"[QuickButton]\r\n" +
		"Button_0_Name=LitR\r\n" +
		"Button_0_Type=1\r\n" +
		"Button_0_Action=echo \\\\r\\n\r\n")
	result, err = ParseXshell(modern)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0] != (Entry{Name: "LitR", Command: `echo \r\n`, Run: false}) {
		t.Fatalf("Xshell 8.2 literal r + backslash-n = %+v", result.Entries)
	}
}
