import os, json, time, shutil, subprocess
from playwright.sync_api import sync_playwright

def opt(page, sel, value=None):
    """Click (or choose a value in) a control inside the Settings panel, then close it."""
    page.click("#openSet")
    page.wait_for_selector("#setDrawer:not([hidden])")
    if value is None:
        page.click(sel)
    else:
        page.select_option(sel, value)
    page.keyboard.press("Escape")
    page.wait_for_selector("#setDrawer", state="hidden")

BIN = "/tmp/sr_native"
SHOTS = "/home/claude/tests/shots"
os.makedirs(SHOTS, exist_ok=True)

def server(root, **extra):
    shutil.rmtree(root, ignore_errors=True)
    os.makedirs(root)
    env = dict(os.environ, SCREENREC_VIDEOS=root + "/Videos", SCREENREC_DATA=root + "/data", SCREENREC_TOKEN="tok", **extra)
    p = subprocess.Popen([BIN], env=env, stdout=subprocess.PIPE, stderr=open(root + "/server.log", "w"), text=True)
    url = p.stdout.readline().strip()
    return p, url

def probe(path):
    out = subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration:stream=codec_name", "-of", "json", path],
                         capture_output=True, text=True).stdout
    j = json.loads(out or "{}")
    return round(float(j.get("format", {}).get("duration", 0)), 2), [s["codec_name"] for s in j.get("streams", [])]

def wait_saved(page):
    page.wait_for_selector("#saved.show", timeout=20000)
    time.sleep(0.3)

results = []
def check(name, ok, info=""):
    results.append((name, ok))
    print(("PASS " if ok else "FAIL ") + name + (" — " + str(info) if info else ""))

with sync_playwright() as pw:
    b = pw.chromium.launch(executable_path="/usr/bin/google-chrome", headless=False, args=[
        "--use-fake-ui-for-media-stream", "--use-fake-device-for-media-stream",
        "--auto-select-desktop-capture-source=Entire screen", "--window-size=560,1000"])

    # ---------- the normal flow ----------
    root = "/tmp/nattest"
    srv, url = server(root)
    page = b.new_page(viewport={"width": 520, "height": 960})
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.on("console", lambda m: m.type == "error" and "favicon" not in m.text and errors.append(m.text))
    page.goto(url)
    page.wait_for_selector("#grid .src")
    time.sleep(0.6)
    page.screenshot(path=SHOTS + "/n1-screens.png")
    tiles = page.eval_on_selector_all("#grid .src .nm", "e=>e.map(x=>x.textContent)")
    check("screens tab lists both screens", tiles == ["Screen 1", "Screen 2"], tiles)
    check("screen 1 chosen by default", "Screen 1" in page.inner_text("#chosen"), page.inner_text("#chosen"))
    check("file type row hidden (always MP4)", page.is_hidden("#rowFmt"))
    check("status says just press record", page.inner_text("#status") == "Press the red button to record.", page.inner_text("#status"))

    page.click(".tabs .tab[data-tab=window]")
    page.wait_for_selector("#grid .src .nm:text('Anti-Blitz 2')")
    time.sleep(0.6)
    wins = page.eval_on_selector_all("#grid .src .nm", "e=>e.map(x=>x.textContent)")
    check("windows tab lists open windows incl. minimized and this app", len(wins) == 4 and any("Notes" in w for w in wins) and "Screen Recorder" in wins, wins)
    check("minimized window shows its icon", page.eval_on_selector("#grid .src:nth-child(3) img", "i=>i.className") == "icon")
    check("tab shows count", page.inner_text(".tabs .tab[data-tab=window]") == "Windows (4)", page.inner_text(".tabs .tab[data-tab=window]"))
    page.click("#grid .src:nth-child(3)")
    time.sleep(0.4)
    check("choosing a minimized window says it will come back up", "brought back up" in page.inner_text("#chosen"), page.inner_text("#chosen"))
    page.screenshot(path=SHOTS + "/n2-windows.png")
    page.click("#grid .src:first-child")
    time.sleep(0.4)
    check("choice saved", json.load(open(root + "/data/settings.json"))["source"] == "window:101")
    check("choice shown", "Anti-Blitz 2" in page.inner_text("#chosen"))

    # settings panel: size, quality, custom bitrate, mic boost
    page.click("#openSet"); page.wait_for_selector("#setDrawer:not([hidden])")
    page.click("#segSize button[data-v='1080']"); time.sleep(0.3)
    page.click("#segQ button[data-v=custom]"); time.sleep(0.3)
    check("custom bitrate slider shows", page.is_visible("#mbps"))
    page.eval_on_selector("#mbps", "e => { e.value = 12; e.dispatchEvent(new Event('input')); e.dispatchEvent(new Event('change')); }")
    time.sleep(0.4)
    check("size note follows custom bitrate", page.inner_text("#sizeNote").startswith("About 9") or page.inner_text("#sizeNote").startswith("About 91"), page.inner_text("#sizeNote"))
    page.screenshot(path=SHOTS + "/n7-settings.png")
    page.keyboard.press("Escape"); time.sleep(0.3)
    st = json.load(open(root + "/data/settings.json"))
    check("size, quality and bitrate saved", st["maxH"] == 1080 and st["quality"] == "custom" and st["bitrateMbps"] == 12, (st["maxH"], st["quality"], st["bitrateMbps"]))
    check("mic boost on by default (+12 dB)", st["micBoostDb"] == 12)
    # mic list
    opt(page, "#optMic + span")
    time.sleep(0.6)
    mics = page.eval_on_selector_all("#micSel option", "e=>e.map(x=>x.textContent)")
    check("microphones listed by name", mics == ["Default microphone", "Headset Microphone (Razer) (default)", "Webcam Microphone"], mics)
    opt(page, "#micSel", "mic-b")
    time.sleep(0.4)
    check("mic choice saved", json.load(open(root + "/data/settings.json"))["nativeMicId"] == "mic-b")
    page.click("#openSet"); page.wait_for_selector("#setDrawer:not([hidden])")
    check("boost slider shows when the mic is on", page.is_visible("#boost") and page.inner_text("#boostV") == "+12 dB", page.inner_text("#boostV"))
    page.keyboard.press("Escape"); time.sleep(0.3)
    # wide window: picker and record panel side by side
    page.set_viewport_size({"width": 1600, "height": 900}); time.sleep(0.5)
    pr = page.eval_on_selector("#pickCard", "e=>e.getBoundingClientRect().toJSON()")
    sr = page.eval_on_selector(".stage", "e=>e.getBoundingClientRect().toJSON()")
    check("wide: side by side, picker gets the space", sr["left"] > pr["right"] - 1 and pr["width"] > 1000, (round(pr["width"]), round(sr["left"])))
    check("wide: options not on the main screen", page.is_hidden("#setDrawer") and page.is_hidden("#recent"))
    page.screenshot(path=SHOTS + "/n8-wide.png")
    page.click(".tabs .tab[data-tab=window]"); time.sleep(0.6)
    page.screenshot(path=SHOTS + "/n8b-wide-windows.png")
    page.click("#openRecs"); time.sleep(0.4)
    check("recordings panel opens", page.is_visible("#recent"))
    page.keyboard.press("Escape"); time.sleep(0.3)
    page.set_viewport_size({"width": 520, "height": 960}); time.sleep(0.4)
    page.click("#grid .src:first-child"); time.sleep(0.3)

    # record a window: 3 s, pause 1.5 s, 1.5 s more, stop with the floating control's Stop
    page.click("#big")
    page.wait_for_function("document.querySelector('#big').classList.contains('on')", timeout=15000)
    time.sleep(1.2)
    check("both meters show while recording", page.is_visible("#mSysL") and page.is_visible("#mMicL"))
    check("picker usable while recording", not page.eval_on_selector("#grid .src:nth-child(2)", "b=>b.disabled"))
    page.click("#grid .src:nth-child(2)")
    time.sleep(0.3)
    check("clicking another window offers a switch", page.is_visible("#switchGo") and "League of Legends" in page.inner_text("#switchGo"), page.inner_text("#switchGo") if page.is_visible("#switchGo") else "")
    page.screenshot(path=SHOTS + "/n3b-switch.png")
    page.click("#switchGo")
    page.wait_for_function("document.querySelector('#chosen').textContent.includes('League')", timeout=5000)
    check("switched while recording", "League of Legends" in page.inner_text("#chosen") and page.is_hidden("#switchBox"))
    check("the switched-to window is highlighted", page.inner_text("#grid .src.on .nm") == "League of Legends")
    w = page.evaluate("async()=>{let m=0;for(let i=0;i<60;i++){m=Math.max(m,parseFloat(document.querySelector('#mSys').style.width));await new Promise(r=>setTimeout(r,30))}return m}")
    check("computer meter moves", w > 10, w)
    time.sleep(1.8)
    page.screenshot(path=SHOTS + "/n3-recording.png")
    page.click("#pause"); time.sleep(1.5)
    t_paused = page.inner_text("#time")
    time.sleep(1.0)
    check("time stands still while paused", page.inner_text("#time") == t_paused, t_paused)
    page.screenshot(path=SHOTS + "/n4-paused.png")
    page.click("#pause"); time.sleep(1.5)
    page.evaluate("window.onPill('stop')")
    wait_saved(page)
    page.screenshot(path=SHOTS + "/n5-saved.png")
    vids = sorted(os.listdir(root + "/Videos/Screen Recordings"))
    dur, codecs = probe(os.path.join(root, "Videos/Screen Recordings", vids[-1]))
    check("saved file has video and sound", codecs == ["h264", "aac"], codecs)
    check("length leaves out the pause (about 4.5 s)", 5.5 <= dur <= 8, dur)
    check("saved line", page.inner_text("#status").startswith("Saved"), page.inner_text("#status"))
    rec0 = json.load(open(root + "/data/settings.json"))["recent"][0]
    check("recent list length matches file", abs(rec0["seconds"] - dur) < 0.3, (rec0["seconds"], dur))

    # screen + hotkey stop; the window hides and comes back
    page.click(".tabs .tab[data-tab=screen]"); time.sleep(0.4)
    page.click("#grid .src:nth-child(2)"); time.sleep(0.3)
    page.click("#big")
    page.wait_for_function("document.querySelector('#big').classList.contains('on')", timeout=15000)
    time.sleep(2)
    page.evaluate("window.onHotkey()")
    wait_saved(page)
    log = open(root + "/server.log").read()
    check("screen recording hid and brought back the window", "window minimize" in log and "window restore" in log)
    check("floating control shown then hidden", "pill on=true" in log and log.rstrip().count("pill on=false") >= 1)

    # only while talking (the stand-in "talks" 2 s of every 7, starting 2 s in)
    page.click("#talkRow"); time.sleep(0.5)
    st = json.load(open(root + "/data/settings.json"))
    check("talk switch saved, mic on", st["voiceOnly"] and st["mic"] and st["voiceHold"] == 2)
    check("fast-forward choice shows, 16x by default", page.is_visible("#segFast") and st["voiceFast"] == 16, page.inner_text("#restNote"))
    page.screenshot(path=SHOTS + "/n10-fast.png")
    page.click("#big")
    page.wait_for_function("document.querySelector('#status').textContent.startsWith('Waiting for you to talk')", timeout=8000)
    check("clock stands still while waiting", page.inner_text("#time") == "0:00")
    page.screenshot(path=SHOTS + "/n9-waiting.png")
    page.wait_for_function("document.querySelector('#status').textContent.startsWith('Recording')", timeout=8000)
    page.wait_for_function("document.querySelector('#status').textContent.startsWith('Fast-forwarding 16')", timeout=8000)
    page.wait_for_function("document.querySelector('#status').textContent.startsWith('Recording')", timeout=8000)
    check("picks back up by itself", True)
    page.wait_for_function("document.querySelector('#status').textContent.startsWith('Fast-forwarding 16')", timeout=8000)
    page.click("#force"); time.sleep(1.2)
    check("record anyway keeps going", page.inner_text("#status").startswith("Recording") and "Only when I talk" in page.inner_text("#force"))
    n0 = len(os.listdir(root + "/Videos/Screen Recordings"))
    page.click("#stop"); wait_saved(page)
    fs = sorted(os.listdir(root + "/Videos/Screen Recordings"))
    dt, ct = probe(os.path.join(root, "Videos/Screen Recordings", fs[-1]))
    check("one video with only the kept parts", len(fs) == n0 and 9 < dt < 13.5, (len(fs), n0, dt))
    check("floating control was told it's waiting", "waiting=true" in open(root + "/server.log").read())
    page.click("#talkRow"); time.sleep(0.4)
    check("switch off again", not json.load(open(root + "/data/settings.json"))["voiceOnly"])
    # "I messed up", with a webcam, zoom, extra tracks and a part of the screen
    page.click("#openSet"); page.wait_for_selector("#setDrawer:not([hidden])")
    page.click("#optCam + span"); page.wait_for_function("document.querySelector('#camView').videoWidth > 0", timeout=8000)
    page.click("#segZoom button[data-v='2']"); page.click("#optTracks + span"); page.click("#optDen + span")
    time.sleep(0.5)
    check("private list shows open programs, not this app", page.inner_text("#privChips").split("\n")[:2] == ["Anti-Blitz 2", "LeagueClientUx"], page.inner_text("#privChips"))
    page.click("#privChips button:nth-child(2)"); time.sleep(0.3)
    page.eval_on_selector("#setDrawer", "e => e.scrollTo(0, 620)"); time.sleep(0.3)
    page.screenshot(path=SHOTS + "/n11-settings2.png")
    page.keyboard.press("Escape"); time.sleep(0.3)
    page.click(".tabs .tab[data-tab=region]"); page.wait_for_selector(".region img")
    time.sleep(0.8)
    bx = page.eval_on_selector(".region", "e=>e.getBoundingClientRect().toJSON()")
    page.mouse.move(bx["x"] + bx["width"] * .25, bx["y"] + bx["height"] * .25); page.mouse.down()
    page.mouse.move(bx["x"] + bx["width"] * .75, bx["y"] + bx["height"] * .75, steps=5); page.mouse.up()
    time.sleep(0.5)
    st = json.load(open(root + "/data/settings.json"))
    check("dragging a box chooses that part", st["source"].startswith("region:1:") and abs(int(st["source"].split(":")[4]) - 1280) < 12, st["source"])
    check("extras saved", st["zoom"] == 2 and st["tracks"] and st["denoise"] and st["cam"] and st["private"] == ["LeagueClientUx.exe"])
    page.screenshot(path=SHOTS + "/n12-region.png")
    page.click("#big")
    page.wait_for_function("document.querySelector('#big').classList.contains('on')", timeout=15000)
    time.sleep(7)
    s0 = page.evaluate("window.__rec.st.seconds")
    page.evaluate("window.onPill('mess')"); time.sleep(1.2)
    s1 = page.evaluate("window.__rec.st.seconds")
    check("I messed up takes time back", s1 < s0 - 0.8, (round(s0, 1), round(s1, 1)))
    check("offers to put it back", page.inner_text("#mess").startswith("Put back"), page.inner_text("#mess"))
    page.screenshot(path=SHOTS + "/n13-mess.png")
    page.click("#mess"); time.sleep(1)
    check("put back", page.evaluate("window.__rec.st.seconds") > s0, round(page.evaluate("window.__rec.st.seconds"), 1))
    time.sleep(3.5)
    page.evaluate("window.onPill('mess')"); time.sleep(1.5)
    page.click("#stop"); wait_saved(page)
    f1 = os.path.join(root, "Videos/Screen Recordings", sorted(os.listdir(root + "/Videos/Screen Recordings"))[-1])
    dm, cm = probe(f1)
    check("one file: picture and three sound tracks", cm == ["h264", "aac", "aac", "aac"], (dm, cm))
    check("no working files left", os.listdir(root + "/data/parts") == [], os.listdir(root + "/data/parts"))
    px = subprocess.run(["ffmpeg", "-v", "error", "-ss", "2", "-i", f1, "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgb24", "-"], capture_output=True).stdout
    w, h = 320, 180
    i = ((h - 5 - 22) * w + w - 5 - 22) * 3
    check("webcam is in the corner", len(px) == w * h * 3 and max(px[i:i+3]) - min(px[i:i+3]) > 60, tuple(px[i:i+3]))
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-ss", "2", "-i", f1, "-frames:v", "1", SHOTS + "/n14-video.png"])

    # the last 30 seconds
    page.click("#openSet"); page.wait_for_selector("#setDrawer:not([hidden])")
    page.click("#optCam + span"); page.click("#optLast + span"); time.sleep(0.5); page.keyboard.press("Escape")
    time.sleep(3)
    check("save button shows", page.is_visible("#saveLast"))
    page.evaluate("window.onPill('last')"); wait_saved(page)
    page.wait_for_function("document.querySelector('#status').textContent.startsWith('Saved the last')", timeout=15000)
    f2 = os.path.join(root, "Videos/Screen Recordings", sorted(os.listdir(root + "/Videos/Screen Recordings"))[-1])
    dl, cl = probe(f2)
    check("last seconds saved", f2 != f1 and 2 < dl < 8 and cl[0] == "h264", (dl, cl))
    page.click("#openSet"); page.click("#optLast + span"); time.sleep(0.8); page.keyboard.press("Escape")
    check("switched off, nothing kept", os.listdir(root + "/data/parts") == [], os.listdir(root + "/data/parts"))
    page.click(".tabs .tab[data-tab=screen]"); page.click("#grid .src:first-child"); time.sleep(0.4)
    # closing the window during a recording saves first
    n_before = len(os.listdir(root + "/Videos/Screen Recordings"))
    page.click("#big")
    page.wait_for_function("document.querySelector('#big').classList.contains('on')", timeout=15000)
    time.sleep(2)
    page.evaluate("window.app.closeRequested()")
    time.sleep(3)
    files = sorted(os.listdir(root + "/Videos/Screen Recordings"))
    d2, c2 = probe(os.path.join(root, "Videos/Screen Recordings", files[-1]))
    check("closing mid-recording saved it", len(files) == n_before + 1 and 1.5 < d2 < 3.5, (len(files), d2))
    check("program closed after saving", srv.poll() == 0, srv.poll())
    check("no page errors", not errors, errors)

    # ---------- when recording by itself fails: offer the old way ----------
    root2 = "/tmp/nattest2"
    srv2, url2 = server(root2, SCREENREC_FAKE_FAIL="1")
    p2 = b.new_page(viewport={"width": 520, "height": 960})
    p2.goto(url2)
    p2.wait_for_selector("#grid .src")
    p2.click("#big")
    p2.wait_for_selector("#status button", timeout=10000)
    check("failure explained", "video encoder didn't start" in p2.inner_text("#status"), p2.inner_text("#status"))
    check("no empty file left", os.listdir(root2 + "/Videos/Screen Recordings") == [])
    p2.screenshot(path=SHOTS + "/n6-fail.png")
    p2.click("#status button")
    p2.wait_for_function("document.querySelector('#big').classList.contains('on')", timeout=15000)
    time.sleep(2)
    p2.click("#stop")
    wait_saved(p2)
    check("the old way records", any(f.endswith(".mp4") for f in os.listdir(root2 + "/Videos/Screen Recordings")))

    # switching to Browser hides the picker
    p2.click("#openSet"); p2.wait_for_selector("#setDrawer:not([hidden])")
    p2.click("#segEng button[data-v=browser]"); time.sleep(0.4)
    check("browser engine hides the picker", p2.is_hidden("#pickCard") and p2.is_visible("#rowFmt") and p2.is_hidden("#rowSize"))
    p2.click("#segEng button[data-v=windows]"); time.sleep(0.6)
    p2.keyboard.press("Escape"); time.sleep(0.3)
    check("windows engine brings it back", p2.is_visible("#pickCard"))
    srv2.terminate()

    # ---------- a build without the windows engine ----------
    root3 = "/tmp/nattest3"
    srv3, url3 = server(root3, SCREENREC_NO_NATIVE="1")
    p3 = b.new_page(viewport={"width": 520, "height": 960})
    p3.goto(url3)
    p3.wait_for_selector("#folder", state="attached")
    time.sleep(0.5)
    check("no engine: no picker, no engine row", p3.is_hidden("#pickCard") and p3.is_hidden("#rowEngine"))
    srv3.terminate()
    b.close()

failed = [n for n, ok in results if not ok]
print(f"\n{len(results) - len(failed)}/{len(results)} passed")
if failed:
    print("FAILED:", failed)
