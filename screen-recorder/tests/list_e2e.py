"""Chapters, rename, pictures and low disk space (binary: /tmp/sr_native)"""
import os, shutil, subprocess, time
from playwright.sync_api import sync_playwright
def ok(n, c, i=""):
    print("PASS" if c else "FAIL", n, i)
def run(free, f):
    root = "/tmp/listtest"; shutil.rmtree(root, ignore_errors=True); os.makedirs(root + "/Videos"); os.makedirs(root + "/data")
    env = dict(os.environ, SCREENREC_VIDEOS=root + "/Videos", SCREENREC_DATA=root + "/data", SCREENREC_TOKEN="tok", SCREENREC_FREE=str(free))
    srv = subprocess.Popen(["/tmp/sr_native"], env=env, stdout=subprocess.PIPE, stderr=open("/tmp/listtest.log", "w"), text=True); url = srv.stdout.readline().strip()
    try:
        with sync_playwright() as pw:
            b = pw.chromium.launch(executable_path="/usr/bin/google-chrome", headless=False); cx = b.new_context(viewport={"width": 1000, "height": 800}, permissions=["clipboard-read", "clipboard-write"])
            p = cx.new_page(); errs = []; p.on("pageerror", lambda e: errs.append(str(e))); p.goto(url); p.wait_for_selector("#grid .src"); f(p, root); ok("no page errors", not errs, errs)
    finally:
        srv.terminate(); srv.wait()
def main(p, root):
    ok("no disk note with room to spare", p.is_hidden("#room"))
    p.click("#big"); p.wait_for_selector("#mark:visible"); time.sleep(3); p.click("#mark"); time.sleep(3); p.evaluate("onPill('mark')"); time.sleep(1.5)
    ok('no false disk warning', 'disk' not in p.inner_text('#status')); p.screenshot(path='/tmp/l2.png'); p.click("#stop"); p.wait_for_function("mode==='idle'", timeout=30000)
    p.click("#openRecs"); time.sleep(.4); p.screenshot(path="/tmp/l3.png")
    p.click("[data-a=chap]"); ok("three chapters with the intro", p.locator(".chrow").count() == 3)
    p.locator(".chrow input").nth(1).fill("Building it"); p.click("#chapCopy"); t = p.evaluate("navigator.clipboard.readText()"); ok("copied", t.startswith("0:00 Intro\n0:0") and "Building it" in t, repr(t)); p.screenshot(path="/tmp/l4.png")
    p.click("#chapClose"); time.sleep(.3); p.click("[data-a=chap]"); ok("names are kept", p.locator(".chrow input").nth(1).input_value() == "Building it"); p.click("#chapClose")
    p.click("[data-a=rename]"); p.fill(".nmedit", "My video: part 1?"); p.keyboard.press("Enter"); time.sleep(.5); ok("renamed", os.listdir(root + "/Videos/Screen Recordings") == ["My video part 1.mp4"], os.listdir(root + "/Videos/Screen Recordings"))
    p.click("[data-a=trim]"); p.wait_for_function("trimVid.readyState>=2"); ok("marks on the bar", p.locator("#tbar .mk").count() == 3)
    p.click("#tPic"); p.wait_for_function("/Saved .*png/.test(tMsg.textContent)"); ok("picture", "My video part 1 picture 1.png" in os.listdir(root + "/Videos/Screen Recordings")); p.screenshot(path="/tmp/l5.png")
def low(p, root):
    time.sleep(2); ok("says how much fits", "minute" in p.inner_text("#room"), p.inner_text("#room"))
def full(p, root):
    p.click("#big"); p.wait_for_function("savedNote.textContent.includes('nearly full')", timeout=20000); ok("stops and saves by itself", len(os.listdir(root + "/Videos/Screen Recordings")) == 1)
run(500e9.__int__(), main); run(int(1.2e9), low); run(int(3e8), full)
