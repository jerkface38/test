# Space Finder

Windows program (Go + WebView2) that says which movies, shows and games are finished and safe to delete, going by a
Watch List spreadsheet. Uses `../screen-recorder/third_party`.

- `names.go` reads titles from file names, `list.go` reads and edits the .xlsx in place, `verdict.go` holds the rules,
  `scan.go` finds files and plans what goes to the Recycle Bin, `server.go` + `web/index.html` are the window.
- Tests: `go test .`, and `tests/e2e.py` on a pretend PC (`go build -o /tmp/sf_app .` first). Both need a Watch List.
- Build: `GOFLAGS=-mod=mod GOPROXY=off GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H=windowsgui -s -w"`.
