package i18n

type HostCatalogMessages struct {
	SelectAll      string
	SelectGroupFmt string
	Order          string
	Manual         string
	Name           string
	IP             string
	// Groups titles the host group tree beside the list, and ResizeGroups is
	// the accessible name of the divider that changes its width.
	Groups       string
	ResizeGroups string
}

// HostCatalogExcelMessages names the spreadsheet of hosts: its sheet and the
// header of each column. What an export writes as a header is what an import
// looks for, in any of the interface languages, so a file written in one
// language opens in another.
type HostCatalogExcelMessages struct {
	Sheet      string
	Group      string
	Name       string
	Address    string
	Port       string
	User       string
	Password   string
	Protocol   string
	ViaSSH     string
	Tags       string
	Notes      string
	SerialLine string
	SerialFlow string
	TLS        string
	Encoding   string
}
