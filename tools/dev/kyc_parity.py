#!/usr/bin/env python3
"""KYC service and nginx parity (known-issues #447). Standard library only, under a second.

    python3 tools/dev/kyc_parity.py                  # the repo's copy of the live nginx file, and the runbook
    python3 tools/dev/kyc_parity.py --conf <file>    # another nginx file (for example one read from the server)

nginx    every location that reaches kyc-api takes a body of at least 10 MB and waits at least 90 s
hosted   on kyc.pypsx.com the hosted page's files (/kyc/hosted/assets/) reach kyc-api, and nginx adds no
         X-Frame-Options or Content-Security-Policy there: kyc-api sets them, frame-ancestors per partner
         (Stage 2, the no-redirect mode); one from nginx would block every partner's frame
runbook  every deploy section of DEPLOY_SINGAPORE.md that recreates kyc-api recreates kyc-worker too, and
         checks that both run one image: the worker carries the walk, the agents and the CDC map

It reads files only. It never contacts a server.
"""
from __future__ import annotations

import argparse
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CONF = ROOT / "b2b/broker-api/deploy/oracle-vm/nginx/pypsx.running.conf"
RUNBOOK = ROOT / "b2b/kyc-service/kyc-go-chromedp/docs/DEPLOY_SINGAPORE.md"

# A sealed document is about 5.6 MB on the wire (4 MiB padded, base64); 10 MB clears it twice over.
MIN_BODY = 10 * 1024 * 1024
# kyc-api answers within its own timeouts; below 90 s nginx would cut a slow answer first.
MIN_TIMEOUT = 90
# What production serves: /v1/kyc/ on :443, and kyc.pypsx.com's two paths. /v1/kyc/ was on :80 as well until
# 2026-12-26: plain HTTP is refused now (#105).
MIN_LOCATIONS = {"/v1/kyc/": 1, "/kyc/": 1, "/v1/kyc-elements/": 1}


def strip_comments(text: str) -> str:
    out = []
    for line in text.splitlines():
        quote, keep = "", []
        for ch in line:
            if quote:
                quote = "" if ch == quote else quote
            elif ch in "\"'":
                quote = ch
            elif ch == "#":
                break
            keep.append(ch)
        out.append("".join(keep))
    return "\n".join(out)


def blocks(text: str, name: str) -> list[tuple[str, str]]:
    """(arguments, body) of every `name args { body }`, nested braces included."""
    out = []
    for m in re.finditer(r"(?<![\w-])%s\b([^{};]*)\{" % name, text):
        depth, i = 1, m.end()
        while i < len(text) and depth:
            depth += {"{": 1, "}": -1}.get(text[i], 0)
            i += 1
        out.append((m.group(1).strip(), text[m.end():i - 1]))
    return out


def outside(body: str) -> str:
    """The directives of a block itself, without its nested blocks."""
    depth, keep = 0, []
    for ch in body:
        if ch == "{":
            depth += 1
        elif ch == "}":
            depth -= 1
        elif depth == 0:
            keep.append(ch)
    return "".join(keep)


def size(value: str) -> int:
    m = re.fullmatch(r"(\d+)([kKmMgG]?)", value)
    if not m:
        raise ValueError(value)
    n = int(m.group(1))
    if n == 0:
        return sys.maxsize  # nginx: 0 switches the check off
    return n * {"": 1, "k": 1 << 10, "m": 1 << 20, "g": 1 << 30}[m.group(2).lower()]


def seconds(value: str) -> int:
    m = re.fullmatch(r"(\d+)(s|m|h)?", value)
    if not m:
        raise ValueError(value)
    return int(m.group(1)) * {None: 1, "s": 1, "m": 60, "h": 3600}[m.group(2)]


def directive(name: str, *scopes: str) -> str | None:
    """The innermost scope that sets it wins, as in nginx."""
    for scope in scopes:
        found = re.findall(r"(?<![\w-])%s\s+([^;]+);" % name, scope)
        if found:
            return found[-1].strip()
    return None


def check_nginx(text: str) -> list[str]:
    problems, seen = [], {}
    text = strip_comments(text)
    for _, server in blocks(text, "server"):
        server_scope = outside(server)
        host = directive("server_name", server_scope) or "?"
        listen = directive("listen", server_scope) or "?"
        for path, loc in blocks(server, "location"):
            if "kyc-api:" not in loc:
                continue
            path = path.split()[-1]
            seen[path] = seen.get(path, 0) + 1
            where = f"{host} (listen {listen}) location {path}"
            scope = outside(loc)
            # nginx's own defaults, where nothing sets them: 1 MB and 60 s.
            body = directive("client_max_body_size", scope, server_scope) or "1m"
            if size(body) < MIN_BODY:
                problems.append(f"{where}: client_max_body_size {body} is under 10 MB: document uploads get 413 (#447)")
            for name in ("proxy_read_timeout", "proxy_send_timeout"):
                value = directive(name, scope, server_scope) or "60s"
                if seconds(value) < MIN_TIMEOUT:
                    problems.append(f"{where}: {name} {value} is under {MIN_TIMEOUT} s")
    for path, want in MIN_LOCATIONS.items():
        if seen.get(path, 0) < want:
            problems.append(f"location {path} reaches kyc-api {seen.get(path, 0)} time(s), want {want}")
    return problems


# The hosted page's files and the partner loader (Stage 2, internal/api/hosted_assets.go).
HOSTED_ASSETS = "/kyc/hosted/assets/"
HOSTED_HOST = "kyc.pypsx.com"


def check_hosted(text: str) -> list[str]:
    problems, found = [], False
    text = strip_comments(text)
    for _, server in blocks(text, "server"):
        server_scope = outside(server)
        if (directive("server_name", server_scope) or "").split()[0:1] != [HOSTED_HOST]:
            continue
        found = True
        reach = [p.split()[-1] for p, loc in blocks(server, "location") if "kyc-api:" in loc and HOSTED_ASSETS.startswith(p.split()[-1])]
        if not reach:
            problems.append(f"{HOSTED_HOST}: no location sends {HOSTED_ASSETS} to kyc-api")
        scopes = [("server", server_scope)] + [(f"location {p.split()[-1]}", outside(loc)) for p, loc in blocks(server, "location") if "kyc-api:" in loc]
        for where, scope in scopes:
            for header in ("X-Frame-Options", "Content-Security-Policy"):
                if re.search(r"(?<![\w-])add_header\s+%s(?![\w-])" % re.escape(header), scope, re.I):
                    problems.append(f"{HOSTED_HOST} {where}: nginx adds {header}; kyc-api sets it per partner (the embed would break)")
    if not found:
        problems.append(f"no server for {HOSTED_HOST}")
    return problems


def check_runbook(text: str) -> list[str]:
    problems = []
    sections = re.split(r"(?m)^## ", text)
    deploys = 0
    for section in sections:
        if "docker run -d --name kyc-api" not in section:
            continue
        deploys += 1
        title = section.splitlines()[0]
        if "docker run -d --name kyc-worker" not in section:
            problems.append(f"DEPLOY_SINGAPORE.md, section {title!r}: recreates kyc-api but not kyc-worker")
    if not deploys:
        problems.append("DEPLOY_SINGAPORE.md: no section recreates kyc-api")
    if "kyc_parity: one image" not in text:
        problems.append("DEPLOY_SINGAPORE.md: the check that both containers run one image is gone (look for 'kyc_parity: one image')")
    return problems


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--conf", default=str(CONF))
    args = ap.parse_args(argv)
    conf = Path(args.conf).read_text(encoding="utf-8")
    problems = check_nginx(conf) + check_hosted(conf)
    if args.conf == str(CONF):
        problems += check_runbook(RUNBOOK.read_text(encoding="utf-8"))
    for p in problems:
        print("FAIL  " + p)
    print("kyc parity: " + ("%d problem(s)" % len(problems) if problems else "OK"))
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
