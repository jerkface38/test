# Screen Recorder

**The Map:** every chunk of this code, why it is the way it is and what it touches: `../code-map/maps/screen-recorder.md`
(see `../code-map/README.md`). Look a chunk up before changing it, update it after. The problems it found are in
`known_problems_test.go`: `PROBLEMS=1 go test -run TestProblem .`

**1.8.0:** sound devices are opened again after a change (`wasapiIn.follow`), chapter marks (`Mark`, `marksAfter`),
disk guard (`noRoom`), rename, pictures out of a video (`list.go`). Tests: `tests/list_e2e.py`, `list_test.go`.

**Phone and Screen Recorder** is a second program from this same source: build with `-X main.appMode=phone` (`mode.go`).
`phone.go` = HTTPS page for the phone, mailbox, receiving its video; `web/phone.html` = the phone, `web/duo.html` = the
PC window; live picture over WebRTC. Test: `tests/phone_e2e.py`.

**1.7.1:** single windows through Windows.Graphics.Capture (`capture_wgc_windows.go`; PrintWindow is the
fallback), honest skipped-picture count (`upTo` in `videoLoop`), warning from the last 10 s only, "minimized" note,
spare shortcut letters (`otherKeys`).

**1.7.0:** Trim (`trim.go`, the `#trim` dialog in `web/index.html`): keep a piece or cut one out of a finished
recording, without re-encoding, into a new file. `joinMP4` handles files with several codec settings and several
sound tracks. The updater also looks in `Desktop\Claude Creations\Claude coding projects\Screen Recorder`.
Fixed: "I messed up" on a whole recording left a short video. Tests: `trim_test.go`, `tests/trim_e2e.py`.

**1.6.0:** the recording core is shared (`rec.go`, behind `backend`): Windows (`winBackend` in
`native_windows.go`) and the Linux test build (`native_fake.go`, ffmpeg) run the same code.
`mp4join.go` reads what Windows writes (fragments, absolute offsets, no tfdt) and joins parts, cuts
and extra sound tracks without re-encoding. `picture.go`: click zoom, part of a screen, private
windows, webcam. `denoise.go`: microphone noise reduction. `extras.go`: server routes for these and
the last 30 seconds. Tests: `rec_test.go`, `mp4join_test.go` (SCREENREC_REAL=<a Windows recording>).

**1.5.0:** fast-forward for the time without talking (`fastStep`, `addFast` in `voice.go`,
`fastFrame` in `native_windows.go`): one picture every speed/fps seconds, only if the screen changed.

**1.4.0:** "Only record while I'm talking" (`voice.go`): pitch-based voice detector on the mic, a gate
that opens/closes the pause clock, 0.8 s lead-in, exact sound re-alignment at each join.
Test with real speech: `SCREENREC_TALK=<48 kHz stereo s16le raw> go test .`

**1.3.0:** screens through DXGI Desktop Duplication (`capture_windows.go`, GDI fallback), own BGRA→NV12
(BT.709 limited) on all cores with box scaling and letterboxing (`nv12.go`), capture and encoding in
parallel (4 frame buffers), switching source mid-recording (`/api/native/switch`), video size
(maxH), Small/Standard/High/Custom bitrate, mic boost (dB), `perf:` lines in app.log every 10 s,
Settings and Recordings drawers, Windows 11 caption colour. Tests: `tests/native_e2e.py` 42 checks.

**1.2.0: records natively** (no browser picker): `native.go` (types, pause clock, audio
convert/resample/mix, unit-tested), `native_windows.go` (GDI capture: BitBlt for screens,
PrintWindow for windows; WASAPI loopback + microphone; Media Foundation Sink Writer → H.264/AAC
fragmented MP4, tries GPU encoder → software → Main profile → plain MP4), `native_fake.go` (Linux
stand-in using ffmpeg). The page has its own picker (Screens / Windows incl. minimized, thumbnails
from `/api/thumb`). Options → How it records → Browser keeps the old getDisplayMedia path.
Tests: `tests/native_e2e.py` (31 checks).

A small Windows screen recorder: one .exe, no install. Go + WebView2 (the same approach as
the Tobidasu Cards Windows program).

- Records the whole screen or one window (the picker is WebView2's own), with computer sound
  and/or the microphone (mixed into one track).
- Saves to `Videos\Screen Recordings` (the Videos known folder, so OneDrive or a moved Videos
  folder is followed), named like Snipping Tool: `Screen Recording 2026-12-20 142133.mp4`.
  "Change folder…" picks another; "Use the Windows folder" goes back.
- MP4 (H.264) by default, WebM as a fallback. Pieces are written to the file every second, so a
  crash keeps what was recorded. On stop, the real length (from the file's own timestamps) is
  written into the header (`mp4fix.go`), because Chrome's recorder never writes it.
- Ctrl+Alt+R stops and saves from anywhere (or shows the window when idle).
- Closing the window during a recording saves it first.
- One copy at a time (port 47681). Starting a newer version closes an older one that isn't
  recording.
- 1.1.0: smaller files (bits per pixel per frame in `bitrate()` in web/index.html; Standard
  0.05, High 0.08, 60 fps x0.7 per frame, caps 10/16 Mbps); the whole screen is chosen with the
  browser flag `--auto-select-desktop-capture-source` set through
  `WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS` (so no picker box; falls back to the box if the engine
  ignores it); a floating Pause/Stop control (`pill_windows.go`, a native window excluded from
  capture with WDA_EXCLUDEFROMCAPTURE); best-effort hiding of the engine's "sharing" bar
  (logged to app.log as "sharing bar candidate"); a sound meter; self-update (`update.go`).
- Updating: put `ScreenRecorder-<version>.zip` (containing ScreenRecorder.exe), a bare .exe or an
  unpacked folder in the program's own folder, Downloads or Desktop. The app checks at start,
  every 10 minutes and from the version box; "Update now" stages and verifies the program
  (`--version-file`), renames the running exe to .old, copies the new one in and starts it; the
  new copy asks the old one to close.
- Settings, log and the WebView2 profile: `%LOCALAPPDATA%\ScreenRecorder`.

## Files

| File | What |
| --- | --- |
| `server.go` | Settings, the local server (127.0.0.1, token), file writing, recent list |
| `main_windows.go` | The window, folder picker (IFileOpenDialog), Show in folder, hotkey, dark title bar |
| `main_other.go` | Linux test build: same server, opened in Chrome |
| `update.go` | Finding, checking and installing a newer version |
| `native.go`, `native_windows.go`, `native_fake.go` | The native recorder (see top) |
| `capture_windows.go` | DXGI Desktop Duplication, GDI screen/window capture, pointer picture |
| `nv12.go` | BGRA → NV12 conversion, scaling, letterbox, pointer drawing (unit-tested) |
| `pill_windows.go` | The floating control, hiding the sharing bar, screen flag, screens count |
| `mp4fix.go` | Writes the length into MP4 (mvhd/tkhd/mdhd + mehd) and WebM (Info/Duration) |
| `web/index.html` | The whole page: UI and recording (getDisplayMedia + MediaRecorder) |
| `third_party/` | go-webview2 (patched: close hook, microphone allowed), go-winloader, x/sys |

## Build

```
export GOFLAGS=-mod=mod GOPROXY=off
# Windows program
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H=windowsgui -s -w" -o ScreenRecorder.exe .
# Linux test server (prints the page address)
go build -o screenrec_linux .
```

Icon: `build/app.ico` → `rsrc -ico build/app.ico -arch amd64 -o rsrc_windows_amd64.syso`
(github.com/akavel/rsrc). The version is `AppVersion` in `server.go`; add a "What's new" entry
in `web/index.html` (`WHATS_NEW`).

## Tests

- `SCREENREC_MEDIA=<folder of recordings> SCREENREC_NEXTBIN=<program built with -X main.AppVersion=1.2.0> go test .`
  checks the length fix against ffprobe and the update logic.
- `tests/update_e2e.py` installs 1.1.0, drops a 1.2.0 zip in a fake Downloads folder and clicks Update now.
- `tests/rec_test.py` (Playwright + Chrome under `xvfb-run`) records MP4 and WebM with a fake
  microphone, pauses, changes folder, uses the hotkey, records 30 s, closes mid-recording, and
  checks that a second copy doesn't start.
