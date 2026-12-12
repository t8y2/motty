module github.com/shibukawa/hwmediacodec

go 1.26.11

require (
	github.com/Eyevinn/mp4ff v0.59.0
	github.com/ebitengine/purego v0.11.1
	github.com/shibukawa/hwmediacodec/mediaformat v0.1.0
	golang.org/x/sys v0.48.0
)

replace github.com/shibukawa/hwmediacodec/mediaformat => ./mediaformat
