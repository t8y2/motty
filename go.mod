module motty

go 1.26.12

require (
	aead.dev/minisign v0.3.0
	github.com/Microsoft/go-winio v0.6.4
	github.com/andybalholm/brotli v1.2.7
	github.com/creack/pty v1.1.24
	github.com/ebitengine/purego v0.11.1
	github.com/hajimehoshi/go-mp3 v0.3.4
	github.com/makiuchi-d/gozxing v0.1.1
	github.com/pelletier/go-toml/v2 v2.4.3
	github.com/pkg/sftp v1.13.13
	github.com/refraction-networking/utls v1.8.2
	github.com/saintfish/chardet v0.0.0-20230101081208-5e3ef4b5456d
	github.com/shibukawa/hwmediacodec v0.6.0
	github.com/vivaui/viva v0.0.0
	github.com/zkrebbekx/go-mermaid v0.4.3
	golang.org/x/crypto v0.60.0
	golang.org/x/image v0.49.0
	golang.org/x/net v0.64.0
	golang.org/x/sys v0.51.0
	golang.org/x/text v0.45.0
	gopkg.in/yaml.v3 v3.0.1
	modernc.org/sqlite v1.62.0
)

require (
	filippo.io/mldsa v1.0.0 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/gorilla/websocket v1.5.1 // indirect
	github.com/klauspost/compress v1.20.2 // indirect
	github.com/kr/fs v0.1.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/shibukawa/hwmediacodec/mediaformat v0.1.0 // indirect
	github.com/srwiley/oksvg v0.1.0 // indirect
	github.com/srwiley/rasterx v0.0.0-20261128041338-3ef3aeed05cd // indirect
	golang.org/x/xerrors v0.0.0-20200804184101-5ec99f83aff1 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

replace github.com/vivaui/viva => ../viva

replace golang.org/x/crypto => ./third_party/golang.org/x/crypto

replace github.com/refraction-networking/utls => ./third_party/github.com/refraction-networking/utls

replace github.com/shibukawa/hwmediacodec => ./third_party/github.com/shibukawa/hwmediacodec

replace github.com/shibukawa/hwmediacodec/mediaformat => ./third_party/github.com/shibukawa/hwmediacodec/mediaformat
