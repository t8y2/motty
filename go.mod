module motty

go 1.26.11

require (
	aead.dev/minisign v0.3.0
	github.com/Microsoft/go-winio v0.6.4
	github.com/andybalholm/brotli v1.2.1
	github.com/creack/pty v1.1.24
	github.com/ebitengine/purego v0.11.1
	github.com/google/uuid v1.6.0
	github.com/gorilla/websocket v1.5.1
	github.com/hajimehoshi/go-mp3 v0.3.4
	github.com/luo-studio/go-tex v0.0.0-20260508062349-60635a3613c5
	github.com/makiuchi-d/gozxing v0.1.1
	github.com/pelletier/go-toml/v2 v2.4.3
	github.com/pkg/sftp v1.13.11
	github.com/refraction-networking/utls v1.8.2
	github.com/shibukawa/hwmediacodec v0.6.0
	github.com/vivaui/viva v0.0.0
	github.com/zkrebbekx/go-mermaid v0.4.3
	golang.org/x/crypto v0.59.0
	golang.org/x/image v0.49.0
	golang.org/x/net v0.62.0
	golang.org/x/sys v0.51.0
	golang.org/x/text v0.45.0
	gopkg.in/yaml.v3 v3.0.1
	modernc.org/sqlite v1.62.0
)

require (
	codeberg.org/go-pdf/fpdf v0.11.1 // indirect
	filippo.io/mldsa v1.0.0 // indirect
	github.com/BurntSushi/freetype-go v0.0.0-20160129220410-b763ddbfe298 // indirect
	github.com/BurntSushi/graphics-go v0.0.0-20160129215708-b43f31a4a966 // indirect
	github.com/BurntSushi/xgb v0.0.0-20210121224620-deaf085860bc // indirect
	github.com/BurntSushi/xgbutil v0.0.0-20190907113008-ad855c713046 // indirect
	github.com/ByteArena/poly2tri-go v0.0.0-20170716161910-d102ad91854f // indirect
	github.com/benoitkugler/textlayout v0.3.2 // indirect
	github.com/benoitkugler/textprocessing v0.0.6 // indirect
	github.com/dlclark/regexp2 v1.12.0 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/go-fonts/latin-modern v0.3.3 // indirect
	github.com/go-text/typesetting v0.3.4 // indirect
	github.com/golang/freetype v0.0.0-20170609003504-e2365dfdc4a0 // indirect
	github.com/klauspost/compress v1.17.4 // indirect
	github.com/kr/fs v0.1.0 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/shibukawa/hwmediacodec/mediaformat v0.1.0 // indirect
	github.com/srwiley/oksvg v0.1.0 // indirect
	github.com/srwiley/rasterx v0.0.0-20261128041338-3ef3aeed05cd // indirect
	github.com/srwiley/scanx v0.0.0-20190309010443-e94503791388 // indirect
	github.com/tdewolff/canvas v0.0.0-20260406091912-5d4f7059846e // indirect
	github.com/tdewolff/font v0.0.0-20260314002930-9f995dac393e // indirect
	github.com/tdewolff/minify/v2 v2.24.11 // indirect
	github.com/tdewolff/parse/v2 v2.8.11 // indirect
	github.com/yuin/goldmark v1.8.2 // indirect
	golang.org/x/xerrors v0.0.0-20200804184101-5ec99f83aff1 // indirect
	modernc.org/knuth v0.5.5 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
	modernc.org/token v1.1.0 // indirect
	star-tex.org/x/tex v0.7.1 // indirect
)

replace github.com/vivaui/viva => ../viva

replace golang.org/x/crypto => ./third_party/golang.org/x/crypto

replace github.com/refraction-networking/utls => ./third_party/github.com/refraction-networking/utls

replace github.com/shibukawa/hwmediacodec => ./third_party/github.com/shibukawa/hwmediacodec

replace github.com/shibukawa/hwmediacodec/mediaformat => ./third_party/github.com/shibukawa/hwmediacodec/mediaformat
