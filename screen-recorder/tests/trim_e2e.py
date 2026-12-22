"""Trim window: SCREENREC_REAL=<a recording> python3 tests/trim_e2e.py (binary: /tmp/sr_native)"""
import json, os, shutil, subprocess, time
from playwright.sync_api import sync_playwright
root = "/tmp/trimtest"
shutil.rmtree(root, ignore_errors=True); os.makedirs(root + "/Videos"); os.makedirs(root + "/data")
src = root + "/Videos/Screen Recording 2026-12-20 224210.mp4"
shutil.copy(os.environ["SCREENREC_REAL"], src)
json.dump({"recent": [{"path": src, "name": os.path.basename(src), "seconds": 237.5, "bytes": os.path.getsize(src), "when": "2026-12-20T22:42:10-08:00"}]}, open(root + "/data/settings.json", "w"))
env = dict(os.environ, SCREENREC_VIDEOS=root + "/Videos", SCREENREC_DATA=root + "/data", SCREENREC_TOKEN="tok")
srv = subprocess.Popen(["/tmp/sr_native"], env=env, stdout=subprocess.PIPE, stderr=open(root + "/log", "w"), text=True)
url = srv.stdout.readline().strip()
def ok(n, c, i=""):
    print("PASS" if c else "FAIL", n, i)
try:
    with sync_playwright() as pw:
        b = pw.chromium.launch(executable_path="/usr/bin/google-chrome", headless=False)
        p = b.new_page(viewport={"width": 1000, "height": 860}); errs = []
        p.on("pageerror", lambda e: errs.append(str(e)))
        p.goto(url); p.wait_for_selector("#grid .src")
        p.click("#openRecs"); p.click("[data-a=trim]"); p.wait_for_selector("#trim[open]")
        p.wait_for_function("trimVid.readyState >= 2", timeout=20000)
        ok("whole recording can't be 'trimmed'", p.is_disabled("#tKeep") and p.is_disabled("#tCut"))
        bar = p.locator("#tbar").bounding_box()
        def drag(h, frac):
            x = p.locator(h).bounding_box()
            p.mouse.move(x["x"] + 7, x["y"] + 20); p.mouse.down(); p.mouse.move(bar["x"] + bar["width"] * frac, x["y"] + 20, steps=8); p.mouse.up()
        drag("#tA", .25); drag("#tB", .5); time.sleep(.6)
        print("    ", p.inner_text("#tTxt")); p.screenshot(path="/tmp/trim.png")
        p.focus("#tA"); a = p.evaluate("T.a"); p.keyboard.press("ArrowRight"); ok("arrow keys move a handle", p.evaluate("T.a") > a)
        want = p.evaluate("T.seconds-T.b+T.a"); p.click("#tCut"); p.wait_for_function("/Saved as/.test(tMsg.textContent)", timeout=30000)
        got = p.evaluate("T.seconds"); ok("cut out", abs(got - want) < .1, (want, got))
        p.wait_for_function("trimVid.readyState >= 2", timeout=20000)
        ok("the browser plays the result", abs(p.evaluate("trimVid.duration") - got) < .1)
        p.click("#tPlay"); time.sleep(1); ok("plays", p.evaluate("trimVid.currentTime") > .3)
        drag("#tB", .1); want = p.evaluate("T.b-T.a"); p.click("#tKeep"); p.wait_for_function("/trimmed 2/.test(tMsg.textContent)", timeout=30000)
        ok("keep only", abs(p.evaluate("T.seconds") - want) < .1)
        p.keyboard.press("Escape"); time.sleep(.3); ok("three files", len(os.listdir(root + "/Videos")) == 3, os.listdir(root + "/Videos"))
        ok("Esc leaves Recordings usable", p.locator("[data-a=trim]").count() == 3)
        ok("other files refused", p.evaluate("fetch('/api/media?t=tok&path=/etc/passwd').then(r=>r.status)") == 400)
        ok("no page errors", not errs, errs)
finally:
    srv.terminate()
