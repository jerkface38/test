"""Phone and Screen Recorder, with one browser as the phone (binary: /tmp/sr_phone)"""
import glob, json, os, shutil, ssl, subprocess, time, urllib.request
from playwright.sync_api import sync_playwright
root = "/tmp/phonetest"; shutil.rmtree(root, ignore_errors=True); os.makedirs(root + "/Videos"); os.makedirs(root + "/data")
env = dict(os.environ, SCREENREC_VIDEOS=root + "/Videos", SCREENREC_DATA=root + "/data", SCREENREC_TOKEN="tok", SCREENREC_IPS="127.0.0.1")
srv = subprocess.Popen(["/tmp/sr_phone"], env=env, stdout=subprocess.PIPE, stderr=open(root + "/log", "w"), text=True); url = srv.stdout.readline().strip()
bad = 0
def ok(n, c, i=""):
    global bad; bad += not c; print("PASS" if c else "FAIL", n, i)
def probe(f):
    j = json.loads(subprocess.run(["ffprobe", "-v", "error", "-show_streams", "-show_format", "-of", "json", f], capture_output=True, text=True).stdout)
    return float(j["format"].get("duration", 0)), [s["codec_name"] for s in j["streams"]]
V = root + "/Videos/Phone and Screen"
try:
    with sync_playwright() as pw:
        a = ["--use-fake-ui-for-media-stream", "--use-fake-device-for-media-stream", "--autoplay-policy=no-user-gesture-required"]
        b = pw.chromium.launch(executable_path="/usr/bin/google-chrome", headless=False, args=a)
        pc = b.new_context(viewport={"width": 1000, "height": 900}).new_page(); errs = []
        pc.on("pageerror", lambda e: errs.append("pc " + str(e))); pc.goto(url); pc.wait_for_selector("#qr svg", state="attached", timeout=8000)
        time.sleep(1); pc.screenshot(path="/tmp/p1.png"); ok("can't record without a phone", pc.is_disabled("#big"))
        addr = pc.evaluate("urls[0]"); print("    ", addr.split("/p/")[0])
        cx = b.new_context(viewport={"width": 400, "height": 800}, ignore_https_errors=True, is_mobile=True); ph = cx.new_page(); ph.on("pageerror", lambda e: errs.append("phone " + str(e)))
        c = ssl.create_default_context(); c.check_hostname = False; c.verify_mode = ssl.CERT_NONE
        for path in ("/", "/p/wrong/", "/api/state", "/p/wrong/say", "/index.html"):
            try: code = urllib.request.urlopen(addr.split("/p/")[0] + path, context=c).status
            except urllib.error.HTTPError as e: code = e.code
            ok("nothing without the code: " + path, code == 404, code)
        ph.goto(addr); ph.click("#go"); pc.wait_for_function("linked()", timeout=20000); pc.wait_for_function("document.getElementById('view').videoWidth>0", timeout=15000)
        ok("live picture on the PC", True, pc.evaluate("[view.videoWidth,view.videoHeight]")); time.sleep(1); pc.screenshot(path="/tmp/p2.png")
        pc.select_option("#lay", "large"); time.sleep(.5)
        pc.click("#big"); pc.wait_for_function("mode==='rec'", timeout=20000); time.sleep(4); ph.screenshot(path="/tmp/p3.png")
        cx.set_offline(True); time.sleep(4); ok("notices a lost phone or keeps going", pc.evaluate("mode") == "rec"); cx.set_offline(False); time.sleep(4)
        pc.screenshot(path="/tmp/p4.png"); pc.click("#big"); pc.wait_for_function("mode==='idle'", timeout=40000); ok("saved", "Saved" in pc.inner_text("#status"), pc.inner_text("#status"))
        d = glob.glob(V + "/*")[0]; fs = sorted(os.listdir(d)); print("    ", fs)
        p, s = probe(glob.glob(d + "/Phone.*")[0]), probe(d + "/Screen.mp4")
        ok("the phone's video is whole after the Wi-Fi gap", p[0] > 11.5, p); ok("screen video", 11 < s[0] < 16, s)
        r = subprocess.run(["ffmpeg", "-v", "error", "-i", glob.glob(d + "/Phone.*")[0], "-fps_mode", "passthrough", "-enc_time_base", "demux", "-f", "null", "-"], capture_output=True, text=True); ok("phone video decodes cleanly", not r.stderr, r.stderr[:300])
        print("    ", open(d + "/How to line them up.txt").read().split("\r\n")[0])
        subprocess.run(["ffmpeg", "-v", "error", "-y", "-ss", "3", "-i", d + "/Screen.mp4", "-frames:v", "1", "/tmp/p5.png"])
        ph.click("#rec"); pc.wait_for_function("mode==='rec'", timeout=20000); time.sleep(3); ph.click("#rec"); pc.wait_for_function("mode==='idle'", timeout=30000); ok("start and stop from the phone", len(os.listdir(V)) == 2)
        pc.select_option("#what", "phone"); time.sleep(1.2); pc.click("#big"); pc.wait_for_function("mode==='rec'", timeout=20000); time.sleep(3); pc.click("#big"); pc.wait_for_function("mode==='idle'", timeout=30000)
        ok("phone only", [x for x in os.listdir(sorted(glob.glob(V + "/*"))[-1])] in (["Phone.mp4"], ["Phone.webm"]), os.listdir(sorted(glob.glob(V + "/*"))[-1]))
        ph.reload(); ph.click("#go"); pc.wait_for_function("!linked()", timeout=20000) if pc.evaluate("!linked()") else None; time.sleep(3); pc.wait_for_function("linked()", timeout=20000); ok("connects again after a reload", True)
        pc.click("#big"); pc.wait_for_function("mode==='rec'", timeout=20000); time.sleep(3); ph.close(); time.sleep(2); pc.click("#big"); time.sleep(3); pc.click("#nowait"); pc.wait_for_function("mode==='idle'", timeout=30000)
        x = sorted(glob.glob(V + "/*"))[-1]; q = probe(glob.glob(x + "/Phone.*")[0]); ok("a phone that dies keeps what it sent", "video" and len(q[1]) == 2, (os.listdir(x), q, pc.inner_text("#status")))
        ok("no page errors", not errs, errs)
finally:
    srv.terminate(); srv.wait()
print("all good" if not bad else f"{bad} failed")
