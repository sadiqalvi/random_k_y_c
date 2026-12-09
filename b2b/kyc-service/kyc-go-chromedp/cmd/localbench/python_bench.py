"""Python side of cmd/localbench: the Python worker's browser model, measured the
same way against the same local test site.

Mirrors services/onboarding_worker/browser.py + transport.py:
  - ONE shared Chrome (channel="chrome", headless, the same launch args),
  - a new BrowserContext + page per applicant (same UA/viewport/locale/timezone,
    stealth init script, image/font/media requests aborted),
  - render = page.goto(wait_until="domcontentloaded"),
  - read   = context.request.get(url)   (no render).

    python cmd/localbench/python_bench.py --site http://127.0.0.1:8765 -n 4
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import statistics
import subprocess
import time

from playwright.async_api import async_playwright

LAUNCH_ARGS = [
    "--disable-blink-features=AutomationControlled",
    "--no-first-run",
    "--no-default-browser-check",
    "--disable-dev-shm-usage",
    "--disable-gpu",
]
UA = ("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
      "(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
STEALTH = "Object.defineProperty(navigator,'webdriver',{get:()=>undefined});"
BLOCKED = {"image", "font", "media"}


def ms(seconds: float) -> float:
    return round(seconds * 1000, 3)


def stats(xs: list[float]) -> dict:
    s = sorted(xs)
    return {"avg": ms(statistics.fmean(s)), "p50": ms(s[len(s) // 2]), "max": ms(s[-1])}


def ps_rows(script: str) -> list[tuple[int, int]]:
    out = subprocess.run(["powershell", "-NoProfile", "-Command", script],
                         capture_output=True, text=True).stdout
    rows = []
    for line in out.strip().splitlines():
        f = line.split()
        if len(f) == 2 and f[0].isdigit() and f[1].isdigit():
            rows.append((int(f[0]), int(f[1])))
    return rows


def proc_rows(name: str) -> list[tuple[int, int]]:
    return ps_rows(f'Get-Process {name} -ErrorAction SilentlyContinue | '
                   'ForEach-Object { "$($_.Id) $($_.PrivateMemorySize64)" }')


async def abort_heavy(route):
    if route.request.resource_type in BLOCKED:
        await route.abort()
    else:
        await route.continue_()


async def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--site", default="http://127.0.0.1:8765")
    ap.add_argument("-n", type=int, default=4)
    ap.add_argument("--reps", type=int, default=3)
    a = ap.parse_args()
    url = a.site + "/page"
    res: dict = {"impl": "python", "n": a.n, "reps": a.reps}

    base_chrome = {p for p, _ in proc_rows("chrome")}
    base_node = {p for p, _ in proc_rows("node")}

    pw = await async_playwright().start()
    t = time.perf_counter()
    browser = await pw.chromium.launch(channel="chrome", headless=True, args=LAUNCH_ARGS)
    res["py_shared_chrome_launch_ms"] = ms(time.perf_counter() - t)

    async def open_one():
        t = time.perf_counter()
        ctx = await browser.new_context(user_agent=UA, viewport={"width": 1920, "height": 1080},
                                        locale="en-PK", timezone_id="Asia/Karachi")
        await ctx.add_init_script(STEALTH)
        await ctx.route("**/*", abort_heavy)
        page = await ctx.new_page()
        return ctx, page, time.perf_counter() - t

    t = time.perf_counter()
    opened = await asyncio.gather(*(open_one() for _ in range(a.n)))
    res["py_context_per_applicant_open_all_ms"] = ms(time.perf_counter() - t)
    res["py_context_per_applicant_open_each_ms"] = stats([o[2] for o in opened])

    renders: list[float] = []
    reads: list[float] = []

    async def work(ctx, page):
        for _ in range(a.reps):
            t = time.perf_counter()
            await page.goto(url, wait_until="domcontentloaded", timeout=45_000)
            await page.content()
            renders.append(time.perf_counter() - t)
        for _ in range(a.reps):
            t = time.perf_counter()
            r = await ctx.request.get(url, timeout=120_000, max_redirects=5)
            await r.text()
            reads.append(time.perf_counter() - t)

    await asyncio.gather(*(work(c, p) for c, p, _ in opened))
    res["py_render_domready_ms"] = stats(renders)
    res["py_read_http_get_ms"] = stats(reads)

    chrome = [(p, m) for p, m in proc_rows("chrome") if p not in base_chrome]
    node = [(p, m) for p, m in proc_rows("node") if p not in base_node]
    me = ps_rows(f'$p = Get-Process -Id {os.getpid()}; "{os.getpid()} $($p.PrivateMemorySize64)"')
    res["py_context_per_applicant_mem_mb"] = {
        "chrome_private_mb": round(sum(m for _, m in chrome) / 2**20, 1),
        "chrome_processes": len(chrome),
    }
    res["py_worker_process_mem_mb"] = round(sum(m for _, m in me) / 2**20, 1)
    res["py_playwright_driver_mem_mb"] = round(sum(m for _, m in node) / 2**20, 1)

    for c, _, _ in opened:
        await c.close()
    await browser.close()
    await pw.stop()
    print(json.dumps(res, indent=2))


if __name__ == "__main__":
    asyncio.run(main())
