package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/i18n"
	"motty/internal/serial"
	"motty/internal/xlsx"
)

// hostSheetState is a catalog covering what the sheet carries: a password host,
// a mosh host, a serial line, a WSL host with no distribution and an RDP host,
// with Chinese names, a nested group, tags and a note.
func hostSheetState(t *testing.T) *State {
	t.Helper()
	state := newTestState(t, freshOptions(t))
	state.hosts = []Host{
		{ID: 1, CatalogID: "host_web", Label: "生产 Web", Group: "生产/华东", Address: "web.example.test", User: "deploy", Port: 2222, Tags: "web, 生产", Notes: "第一批\n迁移中", Auth: authPassword},
		{ID: 2, CatalogID: "host_mosh", Label: "Mosh 跳板", Group: "生产", Address: "mosh.example.test", Port: 22, Terminal: terminalMosh},
		{ID: 3, CatalogID: "host_serial", Label: "串口设备", Protocol: protocolSerial, Address: "/dev/ttyUSB0", Line: serial.Settings{Baud: 115200, DataBits: 7, Parity: serial.ParityEven, StopBits: 2, Flow: serial.FlowHardware}},
		{ID: 4, CatalogID: "host_wsl", Label: "默认发行版", Protocol: protocolWSL},
		{ID: 5, CatalogID: "host_rdp", Label: "Windows 桌面", Protocol: protocolRDP, Address: "rdp.example.test", User: "admin", Port: 3389},
		{ID: 6, CatalogID: "host_vnc", Label: "VNC 桌面", Group: "生产", Protocol: protocolVNC, ViaSSH: true, Address: "vnc.example.test", User: "pi", Port: 5900},
	}
	state.nextHostID = 7
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.hostDataChanged()
	state.save()
	return state
}

// hostSheetSignature is everything the sheet carries of a host, so a round trip
// can be compared on what the file is meant to keep.
func hostSheetSignature(host Host) string {
	line, flow := "", ""
	if host.Protocol == protocolSerial {
		line, flow = host.Line.String(), hostSheetFlow(host.Line.Flow)
	}
	return strings.Join([]string{
		host.Group, host.Label, host.Address, strconv.Itoa(int(host.Port)), host.User,
		hostSheetProtocolOf(host), hostSheetViaSSHOf(host), host.Tags, host.Notes, line, flow,
	}, "\x1f")
}

func hostSheetRow(t *testing.T, cells []string) string {
	t.Helper()
	cell := func(column int) string {
		if column >= len(cells) {
			return ""
		}
		return cells[column]
	}
	port := cell(hostSheetPort)
	if port == "" {
		port = "0"
	}
	return strings.Join([]string{
		cell(hostSheetGroup), cell(hostSheetName), cell(hostSheetAddress), port, cell(hostSheetUser),
		cell(hostSheetProtocol), cell(hostSheetViaSSH), cell(hostSheetTags), cell(hostSheetNotes),
		cell(hostSheetSerialLine), cell(hostSheetSerialFlow),
	}, "\x1f")
}

// exportHostSheet drives the export the way a person does: the menu entry, then
// the dialog's export button, and reads the file back.
func exportHostSheet(t *testing.T, state *State, path string, passwords bool) ([]xlsx.Row, string) {
	t.Helper()
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	state.Click(hitExportHostsExcel)
	if state.modal != modalForm {
		t.Fatalf("export dialog did not open: modal=%v", state.modal)
	}
	if passwords {
		state.Click(hitFormCheckbox)
	}
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("export dialog stayed open: error=%q", state.form.dialogError)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sheet, err := xlsx.Read(data)
	if err != nil {
		t.Fatalf("the exported file does not read as a workbook: %v", err)
	}
	if len(sheet.Rows) == 0 {
		t.Fatal("the exported file has no header")
	}
	return sheet.Rows, state.status
}

func TestHostCatalogExcelRoundTripKeepsEveryConnectionKind(t *testing.T) {
	source := hostSheetState(t)
	path := filepath.Join(t.TempDir(), "hosts.xlsx")
	rows, _ := exportHostSheet(t, source, path, false)
	header := source.hostSheetHeader()
	if got := strings.Join(rows[0].Cells, "\x1f"); got != strings.Join(header[:], "\x1f") {
		t.Fatalf("header = %q, want %q", rows[0].Cells, header)
	}
	if len(rows) != 1+len(source.hosts) {
		t.Fatalf("sheet holds %d rows, want %d", len(rows), 1+len(source.hosts))
	}
	for index, host := range source.hosts {
		if got, want := hostSheetRow(t, rows[index+1].Cells), hostSheetSignature(host); got != want {
			t.Fatalf("row %d = %q, want %q", index+1, got, want)
		}
	}

	imported := newTestState(t, freshOptions(t))
	imported.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	imported.Click(hitImportHostCatalogExcel)
	if imported.modal != modalNone {
		t.Fatalf("import without passwords asked something: modal=%v", imported.modal)
	}
	if len(imported.hosts) != len(source.hosts) {
		t.Fatalf("imported %d hosts, want %d: %+v", len(imported.hosts), len(source.hosts), imported.hosts)
	}
	for index, host := range imported.hosts {
		if got, want := hostSheetSignature(host), hostSheetSignature(source.hosts[index]); got != want {
			t.Fatalf("imported host %d = %q, want %q", index, got, want)
		}
	}
	if group := imported.hostGroupIndex("生产/华东"); group < 0 {
		t.Fatal("the nested group was not imported")
	}
}

func TestHostCatalogExcelExportsOnlyTheCheckedHosts(t *testing.T) {
	state := hostSheetState(t)
	state.hostSelections = []uint32{state.hosts[0].ID, state.hosts[4].ID}
	rows, status := exportHostSheet(t, state, filepath.Join(t.TempDir(), "checked.xlsx"), false)
	if len(rows) != 3 {
		t.Fatalf("sheet holds %d rows, want a header and two hosts", len(rows))
	}
	if rows[1].Cells[hostSheetName] != "生产 Web" || rows[2].Cells[hostSheetName] != "Windows 桌面" {
		t.Fatalf("checked export = %q, %q", rows[1].Cells[hostSheetName], rows[2].Cells[hostSheetName])
	}
	if !strings.Contains(status, "2") {
		t.Fatalf("export status does not say two hosts: %q", status)
	}
}

func TestHostCatalogExcelWritesPasswordsOnlyWhenAsked(t *testing.T) {
	source := hostSheetState(t)
	const secret = "p@ss 字"
	if err := source.secrets.vault.Set(hostPasswordSecretNameForTest(t, source.hosts[0]), secret); err != nil {
		t.Fatal(err)
	}

	plainRows, _ := exportHostSheet(t, source, filepath.Join(t.TempDir(), "plain.xlsx"), false)
	if got := plainRows[1].Cells[hostSheetPassword]; got != "" {
		t.Fatalf("the unchecked export wrote a password: %q", got)
	}
	rows, _ := exportHostSheet(t, source, filepath.Join(t.TempDir(), "with-password.xlsx"), true)
	if got := rows[1].Cells[hostSheetPassword]; got != secret {
		t.Fatalf("checked export password = %q, want %q", got, secret)
	}
}

func TestHostCatalogExcelImportAsksBeforeSavingPasswords(t *testing.T) {
	source := hostSheetState(t)
	const secret = "p@ss 字"
	name := hostPasswordSecretNameForTest(t, source.hosts[0])
	if err := source.secrets.vault.Set(name, secret); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "with-password.xlsx")
	exportHostSheet(t, source, path, true)

	// Connections only: the hosts arrive, the password does not.
	connectionsOnly := newTestState(t, freshOptions(t))
	connectionsOnly.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	connectionsOnly.Click(hitImportHostCatalogExcel)
	if connectionsOnly.modal != modalForm || len(connectionsOnly.hosts) != 0 {
		t.Fatalf("the password question did not come first: modal=%v hosts=%d", connectionsOnly.modal, len(connectionsOnly.hosts))
	}
	connectionsOnly.Click(hitFormBack)
	if len(connectionsOnly.hosts) != len(source.hosts) {
		t.Fatalf("connections-only import added %d hosts", len(connectionsOnly.hosts))
	}
	if _, found, err := connectionsOnly.secrets.vault.Get(hostPasswordSecretNameForTest(t, connectionsOnly.hosts[0])); err != nil || found {
		t.Fatalf("connections-only import saved a password: found=%v err=%v", found, err)
	}

	// Saving them keeps the same value the sheet carried.
	withPasswords := newTestState(t, freshOptions(t))
	withPasswords.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	withPasswords.Click(hitImportHostCatalogExcel)
	if withPasswords.modal != modalForm {
		t.Fatal("the password question did not open")
	}
	withPasswords.Click(hitFormSubmit)
	if len(withPasswords.hosts) != len(source.hosts) {
		t.Fatalf("import with passwords added %d hosts", len(withPasswords.hosts))
	}
	value, found, err := withPasswords.secrets.vault.Get(hostPasswordSecretNameForTest(t, withPasswords.hosts[0]))
	if err != nil || !found || value != secret {
		t.Fatalf("imported password = %q, found=%v err=%v", value, found, err)
	}
}

func TestHostCatalogExcelSkipsBadRowsAndNamesThem(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	header := state.hostSheetHeader()
	rows := [][]xlsx.Cell{
		{xlsx.TextCell("G"), xlsx.TextCell("ok"), xlsx.TextCell("ok.example.test"), xlsx.NumberCell(22), xlsx.TextCell("deploy")},
		{xlsx.TextCell("G"), xlsx.TextCell("no-address")},
		{xlsx.TextCell("G"), xlsx.TextCell("bad-protocol"), xlsx.TextCell("bad.example.test"), xlsx.TextCell(""), xlsx.TextCell(""), xlsx.TextCell(""), xlsx.TextCell("telnet2")},
		{xlsx.TextCell("G"), xlsx.TextCell("bad-port"), xlsx.TextCell("port.example.test"), xlsx.TextCell("abc")},
		{xlsx.TextCell("G"), xlsx.TextCell("serial"), xlsx.TextCell("/dev/ttyUSB0"), xlsx.TextCell(""), xlsx.TextCell(""), xlsx.TextCell(""), xlsx.TextCell("serial")},
		{xlsx.TextCell(""), xlsx.TextCell(""), xlsx.TextCell("named.example.test")},
	}
	data, err := xlsx.Write(xlsx.Sheet{Name: "Hosts", Header: header[:], Rows: rows})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "partial.xlsx")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state.Click(hitImportHostCatalogExcel)
	if len(state.hosts) != 2 {
		t.Fatalf("imported %d hosts, want the two readable rows: %+v", len(state.hosts), state.hosts)
	}
	if len(state.hostCatalogExcel.problems) != 0 || len(state.hostCatalogExcel.document.Hosts) != 0 {
		t.Fatal("the finished import was left pending")
	}
	// Sheets count from one, and the header takes the first row.
	for _, row := range []int{3, 4, 5} {
		if !strings.Contains(state.status, "Row "+strconv.Itoa(row)) {
			t.Fatalf("status %q does not name row %d", state.status, row)
		}
	}
	if !strings.Contains(state.status, fmt.Sprintf(state.messages.HostCatalogExcelMoreProblemsFmt, 1)) {
		t.Fatalf("status %q does not count the rows left out", state.status)
	}
	if !strings.Contains(state.status, "Imported 2 host(s)") {
		t.Fatalf("status %q lost the import count", state.status)
	}
	if len(state.fileNotices.items) != 1 {
		t.Fatalf("the skipped rows raised %d notices, want one", len(state.fileNotices.items))
	}
	if byAddress("named.example.test", state.hosts) < 0 {
		t.Fatal("a row without a name was not named after its address")
	}
}

func TestHostCatalogExcelImportTakesAnEnglishHeaderInChinese(t *testing.T) {
	source := hostSheetState(t)
	source.setLanguage(i18n.English)
	path := filepath.Join(t.TempDir(), "english.xlsx")
	exportHostSheet(t, source, path, false)

	imported := newTestState(t, freshOptions(t))
	imported.setLanguage(i18n.Chinese)
	imported.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	imported.Click(hitImportHostCatalogExcel)
	if len(imported.hosts) != len(source.hosts) {
		t.Fatalf("imported %d hosts, want %d", len(imported.hosts), len(source.hosts))
	}
}

func TestHostCatalogExcelTemplateWithoutHostsRoundTripsToNothing(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.hosts, state.hostGroups = nil, nil
	state.hostDataChanged()
	path := filepath.Join(t.TempDir(), "template.xlsx")
	rows, _ := exportHostSheet(t, state, path, false)
	if len(rows) != 1 {
		t.Fatalf("the template holds %d rows, want only its header", len(rows))
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state.Click(hitImportHostCatalogExcel)
	if len(state.hosts) != 0 || state.status == "" {
		t.Fatalf("importing a template: hosts=%d status=%q", len(state.hosts), state.status)
	}
}

func TestHostCatalogExcelImportNeedsAHeader(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	data, err := xlsx.Write(xlsx.Sheet{Name: "Sheet1", Header: []string{"A", "B"}, Rows: [][]xlsx.Cell{{xlsx.TextCell("x"), xlsx.TextCell("y")}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "no-header.xlsx")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state.Click(hitImportHostCatalogExcel)
	if len(state.hosts) != 0 {
		t.Fatal("a sheet without a header imported hosts")
	}
	if state.status != state.messages.HostCatalogExcelNoHeader {
		t.Fatalf("status = %q, want the missing-header message", state.status)
	}
}

func TestImportMenuOffersTheSpreadsheetBesideTheCatalog(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.Click(hitImportMenu)
	canvas, _ := paintedTexts(state)
	for _, label := range []string{state.messages.ImportCatalog, state.messages.ImportCatalogExcel, state.messages.ExportHosts, state.messages.ExportHostsExcel} {
		if !canvasHasMenuRow(canvas, label) {
			t.Fatalf("the import menu does not offer %q", label)
		}
	}
	state.Click(hitImportMenu)
	clickPageMenuRow(t, state, state.messages.ExportHostsExcel)
	if state.modal != modalForm || state.form.title != state.messages.ExportHostsExcel {
		t.Fatalf("the menu entry opened modal=%v title=%q", state.modal, state.form.title)
	}
	state.Click(hitFormCancel)
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return nil, app.ErrCanceled }
	state.Click(hitImportMenu)
	clickPageMenuRow(t, state, state.messages.ImportCatalogExcel)
	if state.modal != modalNone || len(state.hosts) != 0 {
		t.Fatalf("a canceled import picker: modal=%v hosts=%d", state.modal, len(state.hosts))
	}
}

// hostPasswordSecretNameForTest is where a host's own login password is kept.
func hostPasswordSecretNameForTest(t *testing.T, host Host) string {
	t.Helper()
	name, ok := hostPasswordSecretName(host)
	if !ok {
		t.Fatalf("%q cannot keep a login password", host.Label)
	}
	return name
}

// byAddress is the position of the host reached at address, or -1.
func byAddress(address string, hosts []Host) int {
	for index, host := range hosts {
		if host.Address == address {
			return index
		}
	}
	return -1
}
