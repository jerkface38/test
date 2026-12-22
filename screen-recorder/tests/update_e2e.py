import os, sys, time, shutil, subprocess, zipfile, urllib.request
from playwright.sync_api import sync_playwright

ROOT = "/tmp/uptest"
shutil.rmtree(ROOT, ignore_errors=True)
for d in ("inst", "dl", "data"): os.makedirs(f"{ROOT}/{d}")
OLD, NEW = "/tmp/sr110", "/tmp/sr190"
shutil.copy(OLD, f"{ROOT}/inst/ScreenRecorder"); os.chmod(f"{ROOT}/inst/ScreenRecorder", 0o755)
env = dict(os.environ, SCREENREC_DATA=f"{ROOT}/data", SCREENREC_VIDEOS=f"{ROOT}/V", SCREENREC_TOKEN="tok",
           SCREENREC_SEARCH=f"{ROOT}/dl")
log = open(f"{ROOT}/app.log", "w")
proc = subprocess.Popen([f"{ROOT}/inst/ScreenRecorder"], env=env, stdout=log, stderr=log)
time.sleep(1)
def hello(): return urllib.request.urlopen("http://127.0.0.1:47681/hello", timeout=3).read().decode()
print("running:", hello())

with sync_playwright() as p:
    b = p.chromium.launch(executable_path="/usr/bin/google-chrome", headless=False)
    page = b.new_page(viewport={"width": 500, "height": 900})
    errs = []; page.on("pageerror", lambda e: errs.append(str(e)))
    page.goto("http://127.0.0.1:47681/?t=tok")
    page.wait_for_selector("#folder", state="attached")
    time.sleep(0.5)
    print("banner before download hidden:", page.is_hidden("#upd"))
    # the "source" zip and an older zip must be ignored
    open(f"{ROOT}/dl/ScreenRecorder-1.0.0-source.zip", "wb").write(b"code")
    page.click("#ver"); page.click("#newsCheck"); time.sleep(0.5)
    print("check says:", page.inner_text("#newsMsg")); page.click("#newsClose")
    # download the new version (a zip, like his browser would)
    with zipfile.ZipFile(f"{ROOT}/dl/ScreenRecorder-1.9.0.zip", "w", zipfile.ZIP_DEFLATED) as z:
        z.write(NEW, "ScreenRecorder.exe")
    page.click("#ver"); page.click("#newsCheck"); time.sleep(0.5)
    print("check says:", page.inner_text("#newsMsg")); page.click("#newsClose")
    print("banner:", page.inner_text("#upd").replace("\n", " | "))
    page.screenshot(path="/home/claude/tests/shots/7-update.png")
    page.click("#updGo")
    for i in range(40):
        time.sleep(0.5)
        try:
            if hello().endswith("1.9.0"): break
        except Exception: pass
    print("after update:", hello())
    b.close()
time.sleep(3)
inst = open(f"{ROOT}/inst/ScreenRecorder", "rb").read()
print("installed file is the new program:", inst == open(NEW, "rb").read())
print(".old left behind:", os.path.exists(f"{ROOT}/inst/ScreenRecorder.old"))
print("old process exited:", proc.poll())
print("errors:", errs)
print(open(f"{ROOT}/app.log").read()[-600:])
subprocess.run("pkill -f /uptest/inst/ScreenRecorder", shell=True)
