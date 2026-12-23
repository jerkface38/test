module spacefinder

go 1.24

require (
	github.com/jchv/go-webview2 v0.0.0-00010101000000-000000000000
	golang.org/x/sys v0.0.0-20210218145245-beda7e5e158e
)

require github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect

replace github.com/jchv/go-webview2 => ../screen-recorder/third_party/go-webview2

replace github.com/jchv/go-winloader => ../screen-recorder/third_party/go-winloader

replace golang.org/x/sys => ../screen-recorder/third_party/sys
