"""Space Finder on a pretend PC. WATCHLIST=<xlsx> python3 tests/e2e.py (binary: /tmp/sf_app)"""
import os, shutil, subprocess, time, openpyxl
from playwright.sync_api import sync_playwright
H = "/tmp/sfhome"; shutil.rmtree(H, ignore_errors=True)
def mk(p, gb, days=60):
    p = H + "/" + p; os.makedirs(os.path.dirname(p), exist_ok=True)
    with open(p, "wb") as f: f.truncate(int(gb * 1e9))
    t = time.time() - days * 86400; os.utime(p, (t, t))
M = "D/Movies/"
mk(M + "Get Out 2017 UHD BluRay 1080p DDP 5 1/Get Out 2017 UHD BluRay 1080p.mkv", 9); mk(M + "Get Out 2017 UHD BluRay 1080p DDP 5 1/get.out.nfo", 0.00001); mk(M + "Get Out 2017 UHD BluRay 1080p DDP 5 1/Sample/sample.mkv", .05)
mk(M + "Dune.Part.Two.2024.1080p.WEB-DL.mkv", 7); mk(M + "Dune Part Two 2024 2160p UHD/dune.part.two.2024.2160p.mkv", 31); mk(M + "Dune Part Two 2024 2160p UHD/taxes.pdf", .001)
mk(M + "Resident.Evil.2002.1080p.BluRay.mkv", 8); mk(M + "Shaolin.Soccer.2001.1080p.mkv", 6); mk(M + "Lakeview Terrace 2008 1080p WEB-DL.mkv", 5); mk(M + "Contagion 2011 UHD BluRay 2160p.mkv", 18, 5); mk(M + "Shelter.2026.1080p.WEB.mkv", 6, 3); mk(M + "Crime 101 2026 1080p BluRay.mkv", 11)
mk(M + "Batman Knightfall Part 1 Knightfall 2026 1080p.mkv", 4)
for e in range(1, 9): mk(f"E/Anime/Tomb Raider King S01/Tomb.Raider.King.S01E{e:02}.1080p.mkv", 1.4)
for e in range(5, 10): mk(f"E/Shows/Dexter Resurrection/Season 2/Dexter.Resurrection.S02E{e:02}.2160p.mkv", 6)
mk("E/SteamLibrary/steamapps/common/Big Game/data.pak", 88); mk("E/Backups/old.zip", 40)
os.makedirs(H + "/Desktop/Claude Creations/Watch List"); L = H + "/Desktop/Claude Creations/Watch List/Watch List.xlsx"; shutil.copy(os.environ["WATCHLIST"], L)
srv = subprocess.Popen(["/tmp/sf_app"], env=dict(os.environ, SF_HOME=H), stdout=subprocess.PIPE, stderr=open("/tmp/sf.log", "w"), text=True); url = srv.stdout.readline().strip()
bad = 0
def ok(n, c, i=""):
    global bad; bad += not c; print("PASS" if c else "FAIL", n, "" if c else i)
try:
    with sync_playwright() as pw:
        p = pw.chromium.launch(executable_path="/usr/bin/google-chrome").new_page(viewport={"width": 1120, "height": 800}); errs = []; p.on("pageerror", lambda e: errs.append(str(e)))
        p.goto(url); p.wait_for_selector(".it"); names = lambda: p.locator(".it .nm").all_inner_texts(); tab = lambda t: (p.locator("#tabs button", has_text=t).first.click(), time.sleep(.2))
        n = names(); p.screenshot(path="/tmp/s1.png")
        ok("safe list", any("Get Out" in x for x in n) and any("Dune: Part Two" in x and "twice" in x for x in n) and any("Dexter" in x and "episodes 5-7" in x for x in n) and any("Tomb Raider King" in x and "1-8" in x for x in n) and len(n) == 4, n)
        tab("Finished, waiting"); ok("new files wait", len(names()) == 1 and "Shelter" in names()[0], names())
        tab("Look first"); ok("rewatch note", "Shaolin" in names()[0], names()); p.click("text=OK to delete"); time.sleep(.4); tab("Safe to delete"); ok("and OK'd", any("Shaolin" in x for x in names()))
        tab("Not finished"); ok("not finished", sorted(x.split(" ")[0] for x in names()) == ["Crime", "Dexter:"], names())
        tab("Not on your list"); p.screenshot(path="/tmp/s2.png"); ok("the 2002 Resident Evil isn't called finished", any("Resident Evil 2002" in x for x in names()), names())
        r = p.locator(".it", has_text="Knightfall Part 1"); ok("asks about a name that's close", "Is it Batman: Knightfall Part One?" in r.inner_text(), r.inner_text()); r.get_by_text("Yes", exact=True).click(); time.sleep(.5); ok("yes moves it", not any("Knightfall" in x for x in names()))
        p.locator(".it", has_text="Lakeview").get_by_text("I finished it").click(); p.click("#fGo"); time.sleep(.8); w = openpyxl.load_workbook(L).worksheets[0]; ok("new title in the spreadsheet", [c.value for c in w[w.max_row]][:6] == ["Lakeview Terrace (2008)", "Movie", "Completed", None, None, time.strftime("%Y-%m-%d")], [c.value for c in w[w.max_row]])
        tab("Not finished"); p.locator(".it", has_text="Dexter").get_by_text("I finished it").click(); p.screenshot(path="/tmp/s3.png"); p.fill("#fE", "8"); p.click("#fGo"); time.sleep(.8)
        ok("episode 8 done, 9 not", "episode 9" in [x for x in names() if "Dexter" in x][0], names())
        w = openpyxl.load_workbook(L); s = w.worksheets[0]
        for r in s.iter_rows(min_row=2):
            if r[0].value == "Crime 101": r[2].value = "Completed"
        w.save(L); time.sleep(4); ok("a change made in Excel shows up by itself", not any("Crime" in x for x in names()), names())
        open(os.path.dirname(L) + "/~$Watch List.xlsx", "w").close(); tab("Not finished"); p.locator(".it", has_text="Dexter").get_by_text("I finished it").click(); p.fill("#fE", "9"); p.click("#fGo"); time.sleep(.4); ok("says when Excel has it open", "open in Excel" in p.inner_text("#fW"), p.inner_text("#fW")); p.locator("#dFin [data-x]").click(); os.remove(os.path.dirname(L) + "/~$Watch List.xlsx")
        tab("You have it twice"); ok("twice", names() == ["Dune: Part Two 2024 · 2 files"], names())
        p.locator(".paths input").first.check(); p.click("#del"); p.wait_for_selector("#dDel[open]"); ok("one copy only", len(p.inner_text("#dL").split("\n")) == 1, p.inner_text("#dL")); p.screenshot(path="/tmp/s7.png"); p.locator("#dDel [data-x]").click()
        tab("Games"); ok("games only show", "Big Game" in names()[0] and p.locator(".it input:visible").count() == 0)
        tab("What fills"); p.select_option("#out select", H + "/E"); p.wait_for_selector(".big", timeout=15000); ok("drive", p.locator(".big").first.inner_text().startswith("SteamLibrary"), p.locator(".big").first.inner_text()); p.screenshot(path="/tmp/s4.png")
        tab("Safe to delete"); [p.locator(".it", has_text=t).locator("input").check() for t in ("Get Out", "Dune")]; p.click("#del"); p.wait_for_selector("#dDel[open]"); t = p.inner_text("#dL"); p.screenshot(path="/tmp/s5.png")
        ok("takes a film's folder, but not one with other papers in it", "Get Out 2017 UHD BluRay 1080p DDP 5 1\n" in t + "\n" and "dune.part.two.2024.2160p.mkv" in t, t); p.click("#dGo"); time.sleep(1.2)
        ok("gone to the bin", not os.path.exists(H + "/" + M + "Get Out 2017 UHD BluRay 1080p DDP 5 1") and os.path.exists(H + "/bin/Get Out 2017 UHD BluRay 1080p DDP 5 1") and os.path.exists(H + "/" + M + "Dune Part Two 2024 2160p UHD/taxes.pdf") and not any("Dune" in x for x in names()), names()); p.screenshot(path="/tmp/s6.png")
        ok("backup of the spreadsheet", len(os.listdir(H + "/data/backups")) == 1); ok("no page errors", not errs, errs)
finally: srv.terminate()
print("all good" if not bad else f"{bad} failed")
