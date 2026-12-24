package remotestats

// pdhReading is one instance value from a Windows performance counter.
type pdhReading struct {
	Name  string
	Value float64
	Valid bool
}

// dxgiAdapter is one hardware adapter as DXGI reports it.
type dxgiAdapter struct {
	name      string
	luidHigh  uint32
	luidLow   uint32
	deviceKey string
}

// windowsDisplayAdapter is one present display-class device.
type windowsDisplayAdapter struct {
	name       string
	vendor     string
	hardwareID string
}

type windowsNativeGPU struct {
	Index  int      `json:"index"`
	Name   string   `json:"name,omitempty"`
	Vendor string   `json:"vendor,omitempty"`
	Util   *float64 `json:"util,omitempty"`
	Memory *uint64  `json:"memory,omitempty"`
}
