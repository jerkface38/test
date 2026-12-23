package main

// Two programs come from this source: Screen Recorder, and Phone and Screen Recorder
// (built with -X main.appMode=phone), which adds a phone's camera. They share the recording
// engine, so a fix in one is a fix in both.

var appMode string // "" or "phone"

var (
	AppName   = "Screen Recorder"
	fixedPort = 47681
	helloName = "screenrec "
	dataName  = "ScreenRecorder"
	homePage  = "index.html"
	saveTo    = "Screen Recordings"
)

func init() {
	if appMode == "phone" {
		AppName = "Phone and Screen Recorder"
		AppVersion = "0.1.0"
		fixedPort = 47683
		helloName = "phonescreen "
		dataName = "PhoneAndScreenRecorder"
		homePage = "duo.html"
		saveTo = "Phone and Screen"
	}
}
