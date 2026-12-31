package workbench

import (
	"errors"
	"fmt"
	"log"
	"motty/internal/ftpclient"
	"strconv"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/backup"
	"motty/internal/charset"
	"motty/internal/i18n"
	"motty/internal/serial"
	"motty/internal/vault"
	"motty/internal/xlsx"
)

// The host spreadsheet: one sheet of the connection fields a person reads and
// fills in, which is also the template for adding hosts in bulk. It is the
// list, not the backup: the catalog file keeps every setting and every secret,
// while the sheet keeps what a connection needs and carries password text only
// when the user asked for it.
const hostCatalogExcelName = "motty-hosts.xlsx"

// The sheet's columns, in the order an export writes them. hostSheetColumns is
// how many there are.
const (
	hostSheetGroup = iota
	hostSheetName
	hostSheetAddress
	hostSheetPort
	hostSheetUser
	hostSheetPassword
	hostSheetProtocol
	hostSheetViaSSH
	hostSheetTags
	hostSheetNotes
	hostSheetSerialLine
	hostSheetSerialFlow
	hostSheetTLS
	hostSheetEncoding
	hostSheetWakeMAC
	hostSheetWakeTarget
	hostSheetColumns
)

// errHostCatalogExcelNoHeader says the sheet's first row does not name the
// columns an import needs.
var errHostCatalogExcelNoHeader = errors.New("xlsx: no header row")

// hostCatalogExcelImport is a parsed sheet waiting for the user to say whether
// its passwords are saved with the hosts.
type hostCatalogExcelImport struct {
	document  hostCatalogDocument
	secrets   []hostCatalogSecret
	passwords int
	problems  []hostCatalogExcelProblem
}

// hostCatalogExcelProblem is a row an import could not take, as the user sees
// it: the row number in the sheet and why.
type hostCatalogExcelProblem struct {
	row    int
	reason string
}

// hostSheetHeader is the header an export writes, in the interface language.
func (state *State) hostSheetHeader() [hostSheetColumns]string {
	all := state.messages
	m := all.HostCatalogExcel
	return [hostSheetColumns]string{
		hostSheetGroup:      m.Group,
		hostSheetName:       m.Name,
		hostSheetAddress:    m.Address,
		hostSheetPort:       m.Port,
		hostSheetUser:       m.User,
		hostSheetPassword:   m.Password,
		hostSheetProtocol:   m.Protocol,
		hostSheetViaSSH:     m.ViaSSH,
		hostSheetTags:       m.Tags,
		hostSheetNotes:      m.Notes,
		hostSheetSerialLine: m.SerialLine,
		hostSheetSerialFlow: m.SerialFlow,
		hostSheetTLS:        m.TLS,
		hostSheetEncoding:   m.Encoding,
		hostSheetWakeMAC:    all.FieldWakeMAC,
		hostSheetWakeTarget: all.FieldWakeTarget,
	}
}

// hostSheetColumnsOf finds the columns a header row names. An import accepts a
// header in any interface language, so a sheet written in one opens in another;
// a column it does not know is left alone.
func hostSheetColumnsOf(cells []string) ([hostSheetColumns]int, bool) {
	columns := [hostSheetColumns]int{}
	for index := range columns {
		columns[index] = -1
	}
	aliases := hostSheetAliases()
	for at, cell := range cells {
		column, known := aliases[strings.ToLower(strings.TrimSpace(cell))]
		if !known || columns[column] >= 0 {
			continue
		}
		columns[column] = at
	}
	return columns, columns[hostSheetName] >= 0 && columns[hostSheetAddress] >= 0
}

// hostSheetAliases maps every language's header names to their column.
func hostSheetAliases() map[string]int {
	aliases := make(map[string]int, hostSheetColumns*len(settingsLanguageChoices))
	for _, language := range settingsLanguageChoices {
		all := i18n.For(language)
		m := all.HostCatalogExcel
		for column, name := range [...]string{
			hostSheetGroup:      m.Group,
			hostSheetName:       m.Name,
			hostSheetAddress:    m.Address,
			hostSheetPort:       m.Port,
			hostSheetUser:       m.User,
			hostSheetPassword:   m.Password,
			hostSheetProtocol:   m.Protocol,
			hostSheetViaSSH:     m.ViaSSH,
			hostSheetTags:       m.Tags,
			hostSheetNotes:      m.Notes,
			hostSheetSerialLine: m.SerialLine,
			hostSheetSerialFlow: m.SerialFlow,
			hostSheetTLS:        m.TLS,
			hostSheetEncoding:   m.Encoding,
			hostSheetWakeMAC:    all.FieldWakeMAC,
			hostSheetWakeTarget: all.FieldWakeTarget,
		} {
			aliases[strings.ToLower(strings.TrimSpace(name))] = column
		}
	}
	return aliases
}

// exportHostCatalogExcel offers the sheet's one choice, passwords, then saves
// the file. Like the catalog export, it covers the checked hosts, or all of
// them when nothing is checked.
func (state *State) exportHostCatalogExcel() {
	if state.appAccessBlocked() {
		return
	}
	m := state.messages
	state.openForm(formDialog{
		title:            m.ExportHostsExcel,
		submit:           m.ExportHosts,
		checkLabel:       m.HostCatalogExcelIncludePasswords,
		checkDescription: m.HostCatalogExcelPlaintextNote,
		run: func(state *State, form *formDialog) string {
			data, count, err := state.buildHostCatalogWorkbook(state.exportedHosts(), form.checked)
			switch {
			case errors.Is(err, vault.ErrUnavailable), errors.Is(err, vault.ErrKeyLost),
				errors.Is(err, vault.ErrNeedsConversion), errors.Is(err, vault.ErrWrongPassword):
				return state.hostCatalogExcelPasswordError(err)
			case err != nil:
				return fmt.Sprintf(state.messages.HostCatalogExcelExportFailedFmt, err)
			}
			state.writeExportedHostCatalog(data, count, state.hostWorkbookExportFile())
			return ""
		},
	})
}

// buildHostCatalogWorkbook renders hosts as the sheet. With includePasswords it
// reads each host's own saved password, which leaves the sheet in plain text;
// the dialog says so before this runs.
func (state *State) buildHostCatalogWorkbook(hosts []Host, includePasswords bool) ([]byte, int, error) {
	if includePasswords && state.secrets.vault != nil && state.secrets.vault.NeedsConversion() {
		return nil, 0, vault.ErrNeedsConversion
	}
	header := state.hostSheetHeader()
	rows := make([][]xlsx.Cell, 0, len(hosts))
	for _, host := range hosts {
		password := ""
		if includePasswords {
			if state.secrets.vault == nil {
				return nil, 0, vault.ErrUnavailable
			}
			// Excel drops both Credential and PromptUsername, so never attach a
			// shared credential's password to a row whose login is blank.
			if !(host.PromptUsername && !host.askedUser && state.usesPasswordCredential(host)) {
				name, ok := state.hostPasswordSecretNameForCopy(host)
				if ok {
					value, found, err := state.secrets.vault.Get(name)
					if err != nil {
						return nil, 0, err
					}
					if found {
						password = value
					}
				}
			}
		}
		serialLine, serialFlow := "", ""
		if host.Protocol == protocolSerial {
			serialLine, serialFlow = host.Line.String(), hostSheetFlow(host.Line.Flow)
		}
		port := xlsx.TextCell("")
		if host.Port > 0 {
			port = xlsx.NumberCell(int(host.Port))
		}
		user := host.User
		if user == "" {
			// Excel drops the shared credential link, so carry its login name
			// alongside its password (storedLogin respects PromptUsername).
			user = state.storedLogin(host)
		}
		row := make([]xlsx.Cell, hostSheetColumns)
		row[hostSheetGroup] = xlsx.TextCell(host.Group)
		row[hostSheetName] = xlsx.TextCell(host.Label)
		row[hostSheetAddress] = xlsx.TextCell(host.Address)
		row[hostSheetPort] = port
		row[hostSheetUser] = xlsx.TextCell(user)
		row[hostSheetPassword] = xlsx.TextCell(password)
		row[hostSheetProtocol] = xlsx.TextCell(hostSheetProtocolOf(host))
		row[hostSheetViaSSH] = xlsx.TextCell(hostSheetViaSSHOf(host))
		row[hostSheetTags] = xlsx.TextCell(host.Tags)
		row[hostSheetNotes] = xlsx.TextCell(host.Notes)
		row[hostSheetSerialLine] = xlsx.TextCell(serialLine)
		row[hostSheetSerialFlow] = xlsx.TextCell(serialFlow)
		encoding := ""
		if host.Encoding != "" && host.Encoding != charset.UTF8 {
			encoding = host.Encoding
		}
		row[hostSheetTLS] = xlsx.TextCell(hostSheetYesNoOf(host.Protocol == protocolSPICE && host.SpiceTLS))
		row[hostSheetEncoding] = xlsx.TextCell(encoding)
		row[hostSheetWakeMAC] = xlsx.TextCell(host.WakeMAC)
		row[hostSheetWakeTarget] = xlsx.TextCell(host.WakeTarget)
		rows = append(rows, row)
	}
	data, err := xlsx.Write(xlsx.Sheet{
		Name:        state.messages.HostCatalogExcel.Sheet,
		Header:      header[:],
		Rows:        rows,
		WrapColumns: []int{hostSheetNotes},
	})
	if err != nil {
		return nil, 0, err
	}
	return data, len(hosts), nil
}

// hostSheetProtocol is how the sheet names a host's connection: the transport
// the host record keeps, with SSH's empty value spelled out and the terminal
// transports named beside it.
func hostSheetProtocolOf(host Host) string {
	switch host.Terminal {
	case terminalMosh:
		return "mosh"
	case terminalET:
		return "et"
	}
	switch host.Protocol {
	case protocolSFTP:
		return "sftp"
	case protocolFTP:
		switch host.FTPMode {
		case ftpclient.TLSImplicit:
			return "ftps"
		case ftpclient.TLSOff:
			return "ftp"
		}
		return "ftpes"
	case protocolTelnet:
		return "telnet"
	case protocolSerial:
		return "serial"
	case protocolVNC:
		return "vnc"
	case protocolRDP:
		return "rdp"
	case protocolSPICE:
		return "spice"
	case protocolWSL:
		return "wsl"
	case protocolLocal:
		return "local"
	case protocolADB:
		return "adb"
	case protocolWeb:
		return "web"
	}
	return "ssh"
}

// hostSheetTransport is the saved transport a sheet's protocol cell names, and
// false for one Motty does not have.
func hostSheetTransport(name string) (savedTransport, bool) {
	switch name {
	case "", "ssh":
		return savedTransport{}, true
	case "mosh":
		return savedTransport{Terminal: "mosh"}, true
	case "et":
		return savedTransport{Terminal: "et"}, true
	case "sftp":
		return savedTransport{Protocol: "sftp"}, true
	case "ftp":
		return savedTransport{Protocol: "ftp", FTPMode: ftpclient.TLSOff}, true
	case "ftps":
		return savedTransport{Protocol: "ftp", FTPMode: ftpclient.TLSImplicit}, true
	case "ftpes":
		return savedTransport{Protocol: "ftp"}, true
	case "telnet":
		return savedTransport{Protocol: "telnet"}, true
	case "serial":
		return savedTransport{Protocol: "serial"}, true
	case "vnc":
		return savedTransport{Protocol: "vnc"}, true
	case "rdp":
		return savedTransport{Protocol: "rdp"}, true
	case "spice":
		return savedTransport{Protocol: "spice"}, true
	case "wsl":
		return savedTransport{Protocol: "wsl"}, true
	case "local":
		return savedTransport{Protocol: "local"}, true
	case "adb":
		return savedTransport{Protocol: "adb"}, true
	case "web":
		return savedTransport{Protocol: "web"}, true
	}
	return savedTransport{}, false
}

// hostSheetFlow is a serial line's flow control as the sheet names it.
func hostSheetFlow(flow serial.Flow) string {
	switch flow {
	case serial.FlowHardware:
		return "rtscts"
	case serial.FlowSoftware:
		return "xonxoff"
	}
	return ""
}

// hostSheetViaSSH is the sheet's yes for a remote desktop reached over SSH,
// which is what makes the desktop port reachable from the server itself.
func hostSheetViaSSHOf(host Host) string {
	return hostSheetYesNoOf(host.ViaSSH)
}

// hostSheetYesNoOf writes the sheet's yes for a switch that is on, empty for
// one that is off.
func hostSheetYesNoOf(on bool) string {
	if on {
		return "yes"
	}
	return ""
}

// hostSheetViaSSHValue reads that cell: an empty cell and the words for no are
// no, and anything else is yes.
func hostSheetViaSSHValue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "no", "false", "0":
		return false
	}
	return true
}

// hostCatalogExcelPasswordError is the message for a password the sheet could
// not read or write.
func (state *State) hostCatalogExcelPasswordError(err error) string {
	return fmt.Sprintf(state.messages.HostCatalogExcelPasswordReadFailedFmt, state.vaultErrorText(err))
}

func (state *State) hostWorkbookFilterName() string {
	return state.noteText("Excel workbook", "Excel 工作簿", "Книга Excel")
}

// hostWorkbookExportFile is how the sheet is saved: the picker's title, the
// name it offers and the one filter it accepts.
func (state *State) hostWorkbookExportFile() hostExportFile {
	return hostExportFile{
		title:         state.messages.ExportHostsExcel,
		suggestedName: hostCatalogExcelName,
		extension:     "xlsx",
		filterName:    state.hostWorkbookFilterName(),
		filterPattern: "*.xlsx",
	}
}

// importHostCatalogExcel asks for a sheet and adds the hosts it holds. A sheet
// with passwords asks first whether they are saved, as importing them is not
// what reading a file implies.
func (state *State) importHostCatalogExcel() {
	m := state.messages
	title := m.HostCatalogExcelPickerTitle
	state.pickFileContentLimited(app.OpenFileOptions{
		Title:           title,
		ShowHiddenFiles: true,
		Filters:         []app.FileFilter{{Name: state.hostWorkbookFilterName(), Pattern: "*.xlsx"}},
	}, backup.MaxSize+1<<16, func(_ string, data []byte, tooLarge bool, err error) {
		switch {
		case errors.Is(err, app.ErrCanceled):
			return
		case tooLarge:
			state.showFileReadFailure(title, backup.ErrTooLarge, m.ActionFeedback.BackupTooLarge)
			return
		case isPickedFileReadError(err):
			state.showFileReadFailure(title, err, m.HostCatalogExcelImportFailed)
			return
		case err != nil:
			state.showActionFailure(title, err, m.ActionFeedback.FilePickerFailed)
			return
		}
		state.importHostCatalogExcelData(data)
	})
}

// importHostCatalogExcelData imports a sheet whose bytes are already at hand.
func (state *State) importHostCatalogExcelData(data []byte) {
	m := state.messages
	title := m.HostCatalogExcelPickerTitle
	imported, err := state.readHostCatalogWorkbook(data)
	if err != nil {
		if errors.Is(err, errHostCatalogExcelNoHeader) {
			state.showActionFailure(title, err, m.HostCatalogExcelNoHeader)
			return
		}
		detail := m.HostCatalogExcelImportFailed
		if errors.Is(err, xlsx.ErrTooLarge) {
			detail = m.ActionFeedback.BackupTooLarge
		}
		state.showFileReadFailure(title, err, detail)
		return
	}
	state.hostCatalogExcel = imported
	if imported.passwords > 0 {
		state.openForm(formDialog{
			title:       m.Tools.ImportPasswordPreviewTitle,
			description: fmt.Sprintf(m.HostCatalogExcelPasswordsFmt, imported.passwords),
			submit:      m.Tools.ImportSavePasswords,
			backLabel:   m.Tools.ImportConnectionsOnly,
			cancel: func(state *State) {
				state.hostCatalogExcel = hostCatalogExcelImport{}
			},
			back: func(state *State, _ *formDialog) {
				state.commitHostCatalogExcel(false)
			},
			run: func(state *State, _ *formDialog) string {
				return state.commitHostCatalogExcel(true)
			},
		})
		return
	}
	state.commitHostCatalogExcel(false)
}

// readHostCatalogWorkbook reads the first sheet of an Excel workbook into the
// catalog document the plain catalog import already knows how to apply, so a
// row follows the same validation, duplicate rule and group handling as a
// catalog entry.
func (state *State) readHostCatalogWorkbook(data []byte) (hostCatalogExcelImport, error) {
	m := state.messages
	sheet, err := xlsx.Read(data)
	if err != nil {
		return hostCatalogExcelImport{}, err
	}
	if len(sheet.Rows) == 0 {
		return hostCatalogExcelImport{}, errHostCatalogExcelNoHeader
	}
	columns, ok := hostSheetColumnsOf(sheet.Rows[0].Cells)
	if !ok {
		return hostCatalogExcelImport{}, errHostCatalogExcelNoHeader
	}
	imported := hostCatalogExcelImport{document: hostCatalogDocument{
		Format:  hostCatalogFormat,
		Version: hostCatalogSchemaVersion,
		Hosts:   make([]savedHost, 0, len(sheet.Rows)),
	}}
	skip := func(row int, reason string) {
		imported.problems = append(imported.problems, hostCatalogExcelProblem{row: row, reason: reason})
	}
	usedIDs := make(map[string]struct{}, len(sheet.Rows))
	for _, row := range sheet.Rows[1:] {
		cell := func(column int) string {
			if column < 0 || column >= len(row.Cells) {
				return ""
			}
			return row.Cells[column]
		}
		value := func(column int) string { return strings.TrimSpace(cell(column)) }
		// A password is exactly what the user typed, spaces included.
		password := cell(columns[hostSheetPassword])
		if strings.TrimSpace(password) == "" {
			password = ""
		}
		name := value(columns[hostSheetName])
		protocol := strings.ToLower(value(columns[hostSheetProtocol]))
		transport, known := hostSheetTransport(protocol)
		if !known {
			skip(row.Number, fmt.Sprintf(m.HostCatalogExcelBadProtocolFmt, value(columns[hostSheetProtocol])))
			continue
		}
		transport.ViaSSH = hostSheetViaSSHValue(value(columns[hostSheetViaSSH]))
		if transport.Protocol == "spice" {
			transport.TLS = hostSheetViaSSHValue(value(columns[hostSheetTLS]))
		}
		transport.Encoding = value(columns[hostSheetEncoding])
		address := value(columns[hostSheetAddress])
		if name == "" {
			// The host form names a host after its address when none is given.
			name = address
		}
		// A WSL host with no distribution, or a local shell host with the
		// default shell, may leave its address blank; every other connection
		// names where it connects.
		if address == "" && (name == "" || transport.Protocol != "wsl" && transport.Protocol != "local") {
			skip(row.Number, m.HostCatalogExcelNoAddress)
			continue
		}
		port := 0
		if text := value(columns[hostSheetPort]); text != "" {
			number, err := strconv.ParseUint(text, 10, 16)
			if err != nil || number == 0 {
				skip(row.Number, fmt.Sprintf(m.HostCatalogExcelBadPortFmt, text))
				continue
			}
			port = int(number)
		}
		if transport.Protocol == "serial" {
			transport.Line, transport.Flow = value(columns[hostSheetSerialLine]), strings.ToLower(value(columns[hostSheetSerialFlow]))
			if transport.Line == "" {
				skip(row.Number, m.HostCatalogExcelSerialLine)
				continue
			}
		}
		entry := savedHost{
			Label: name, Group: value(columns[hostSheetGroup]), Address: address, User: value(columns[hostSheetUser]),
			Tags: hostSheetTagList(value(columns[hostSheetTags])), Notes: cell(columns[hostSheetNotes]),
			Port: uint16(port), savedTransport: transport,
			WakeMAC: value(columns[hostSheetWakeMAC]), WakeTarget: value(columns[hostSheetWakeTarget]),
		}
		host, valid := state.hostFromCatalogEntry(entry)
		if !valid {
			skip(row.Number, m.HostCatalogExcelBadRow)
			continue
		}
		// Two rows sharing an address, user and port with different names must
		// receive distinct catalog IDs so their passwords do not collide.
		entry.ID = uniqueCatalogID("", host, usedIDs)
		host.CatalogID = entry.ID
		if password != "" {
			if secretName, keeps := hostPasswordSecretName(host); keeps {
				imported.secrets = append(imported.secrets, hostCatalogSecret{Name: secretName, Value: password})
				imported.passwords++
			}
		}
		imported.document.Hosts = append(imported.document.Hosts, entry)
	}
	return imported, nil
}

// hostSheetTags splits a tag cell the way the host form does.
func hostSheetTagList(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	tags := make([]string, 0, 4)
	for _, tag := range strings.Split(text, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

// commitHostCatalogExcel adds the parsed sheet, with its passwords when the user
// chose to save them. The form's error line takes the reason a save failed.
func (state *State) commitHostCatalogExcel(withPasswords bool) string {
	pending := state.hostCatalogExcel
	document := pending.document
	if withPasswords {
		document.Secrets = pending.secrets
	}
	var added, duplicates int
	if withPasswords {
		var err error
		added, duplicates, err = state.applyHostCatalogWithSecrets(document)
		if err != nil {
			return state.hostPasswordSaveError(err)
		}
	} else {
		added, duplicates = state.applyHostCatalog(document)
		if added > 0 {
			state.save()
		}
	}
	state.hostCatalogExcel = hostCatalogExcelImport{}
	state.status = fmt.Sprintf(state.messages.HostCatalogImportedFmt, added, duplicates)
	state.notifyHostCatalogExcelProblems(pending.problems)
	return ""
}

// notifyHostCatalogExcelProblems reports the rows the sheet lost without hiding
// the import's own count: the status line keeps both, and a warning says the
// rows by number.
func (state *State) notifyHostCatalogExcelProblems(problems []hostCatalogExcelProblem) {
	if len(problems) == 0 {
		return
	}
	m := state.messages
	parts := make([]string, 0, 4)
	for index, problem := range problems {
		if index == 3 {
			break
		}
		parts = append(parts, fmt.Sprintf(m.HostCatalogExcelProblemFmt, problem.row, problem.reason))
	}
	if more := len(problems) - len(parts); more > 0 {
		parts = append(parts, fmt.Sprintf(m.HostCatalogExcelMoreProblemsFmt, more))
	}
	detail := strings.Join(parts, "\n")
	log.Printf("motty: %s: %d row(s) not imported", m.HostCatalogExcelPickerTitle, len(problems))
	state.status = strings.TrimSpace(state.status + " " + strings.Join(parts, " "))
	state.fileNotices.show(m.HostCatalogExcelPickerTitle, detail, components.ToastWarning)
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}
