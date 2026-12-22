import os, sys, json, time, subprocess, shutil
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

ROOT = "/tmp/srtest"
shutil.rmtree(ROOT, ignore_errors=True)
os.makedirs(ROOT + "/pick", exist_ok=True)
env = dict(os.environ, SCREENREC_VIDEOS=ROOT + "/Videos", SCREENREC_DATA=ROOT + "/data",
           SCREENREC_TOKEN="testtoken", SCREENREC_PICK=ROOT + "/pick", SCREENREC_MONITORS="2")
srv = subprocess.Popen(["/tmp/sr110"], env=env, stdout=subprocess.PIPE, stderr=open(ROOT + "/server.log", "w"), text=True)
url = srv.stdout.readline().strip()
print("server", url)
shots = "/home/claude/tests/shots"
os.makedirs(shots, exist_ok=True)

def probe(path):
    out = subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration,format_name:stream=codec_type,codec_name,width,height,avg_frame_rate",
                          "-of", "json", path], capture_output=True, text=True)
    return json.loads(out.stdout or "{}"), out.stderr.strip()

def files(d):
    return sorted(os.listdir(d)) if os.path.isdir(d) else []

try:
    with sync_playwright() as p:
        b = p.chromium.launch(executable_path="/usr/bin/google-chrome", headless=False, args=[
            "--use-fake-ui-for-media-stream", "--use-fake-device-for-media-stream",
            "--auto-select-desktop-capture-source=Entire screen", "--window-size=520,900"])
        page = b.new_page(viewport={"width": 500, "height": 860})
        errors = []
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.on("console", lambda m: m.type == "error" and errors.append(m.text))
        page.goto(url)
        page.wait_for_selector("#folder:not(:text('…'))", state="attached")
        opt(page, "#segEng button[data-v=browser]"); time.sleep(0.5)
        page.screenshot(path=shots + "/1-idle.png")
        print("folder shown:", page.inner_text("#folder").replace("\n", " | "))

        def record(seconds, pause=0, label=""):
            page.click("#big")
            page.wait_for_function("document.querySelector('#big').classList.contains('on')", timeout=15000)
            time.sleep(1.2)
            print(label, "meter peak:", round(page.evaluate("window.__rec.meter ? window.__rec.meter.maxPeak : -1"), 3),
                  "meter visible:", page.is_visible("#meters"), "bitrate:", page.evaluate("window.__rec.vbits"))
            print(label, "mime:", page.evaluate("window.__rec.mime"), "size:", page.evaluate("window.__rec.size"))
            time.sleep(seconds)
            if pause:
                page.click("#pause"); time.sleep(pause)
                page.screenshot(path=shots + f"/{label}-paused.png")
                page.click("#pause"); time.sleep(1.5)
            page.screenshot(path=shots + f"/{label}-recording.png")
            page.click("#stop")
            page.wait_for_selector("#saved.show", timeout=20000)
            time.sleep(0.3)
            page.screenshot(path=shots + f"/{label}-saved.png")
            print(label, "status:", page.inner_text("#status"))

        # 1: mp4, mic on (fake beep), with a pause
        opt(page, "#optMic + span")
        time.sleep(0.5)
        record(4, pause=2, label="2-mp4")
        d = ROOT + "/Videos/Screen Recordings"
        fs = files(d); print("files:", fs)
        info, err = probe(os.path.join(d, fs[-1])); print(json.dumps(info), err)

        # 2: webm, 60 fps, high
        opt(page, "#segFmt button[data-v=webm]"); opt(page, "#segFps button[data-v='60']"); opt(page, "#segQ button[data-v=high]")
        time.sleep(0.5)
        record(3, label="3-webm")
        fs = files(d); print("files:", fs)
        info, err = probe(os.path.join(d, [f for f in fs if f.endswith(".webm")][-1])); print(json.dumps(info), err)

        # 3: change folder, record mp4 again without mic
        opt(page, "#segFmt button[data-v=mp4]"); opt(page, "#optMic + span"); opt(page, "#segFps button[data-v='30']")
        opt(page, "#change"); time.sleep(0.5)
        print("after change:", page.inner_text("#folder").replace("\n", " | "))
        record(2, label="4-pick")
        print("pick files:", files(ROOT + "/pick"))
        page.screenshot(path=shots + "/5-recent.png", full_page=True)

        # hotkey stop
        page.click("#big")
        page.wait_for_function("document.querySelector('#big').classList.contains('on')", timeout=15000)
        time.sleep(1.5)
        page.evaluate("window.onHotkey()")
        page.wait_for_selector("#saved.show", timeout=20000)
        print("hotkey stop ok:", page.inner_text("#status"))

        # use default again, settings persisted
        opt(page, "#useDefault"); time.sleep(0.5)
        print("settings:", open(ROOT + "/data/settings.json").read()[:400])
        page.click("#ver"); time.sleep(0.3); page.screenshot(path=shots + "/6-news.png"); page.click("#newsClose")
        # long recording, then close the window while recording: it must save first
        page.click("#big")
        page.wait_for_function("document.querySelector('#big').classList.contains('on')", timeout=15000)
        time.sleep(30)
        print("30 s in, bytes:", page.evaluate("window.__rec.bytes"))
        # a second copy must not start; it asks this one to show
        out = subprocess.run(["/tmp/sr110"], env=env, capture_output=True, text=True, timeout=10).stdout
        print("second copy says:", out.strip())
        # a newer copy must not replace a copy that is recording
        nxt = subprocess.run(["/tmp/sr190"], env=env, capture_output=True, text=True, timeout=10).stdout
        print("newer copy while recording says:", nxt.strip()[:60])
        page.evaluate("window.app.closeRequested()")
        time.sleep(3)
        print("server exited:", srv.poll())
        print("errors:", errors)
        b.close()
    d = ROOT + "/Videos/Screen Recordings"
    for f in files(d) + ["../../pick/" + x for x in files(ROOT + "/pick")]:
        info, err = probe(os.path.join(d, f))
        print("final:", f, info.get("format", {}).get("duration"), [s["codec_name"] for s in info.get("streams", [])], err[:100])
finally:
    srv.terminate()
    print(open(ROOT + "/server.log").read()[-1500:])
