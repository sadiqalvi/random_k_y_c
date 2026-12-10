#!/usr/bin/env python3
"""Merge the KYC API's OpenAPI description into the Broker API's.

b2b/kyc-service/kyc-go-chromedp/docs/openapi.json is generated from kyc-api's route
table (internal/api/openapi.go; KYC_OPENAPI_UPDATE=1 go test ./internal/api -run
TestOpenAPIFilesAreCurrent). brokerapi.pypsx.com serves /v1/kyc/* from kyc-api, but
its /openapi.json and the API reference come from the Broker API's embedded
b2b-openapi.json, which had one KYC path (owner D10, 2026-11-29). This writes every
KYC operation and the KYC* schemas into it. Run after the KYC description changes;
TestOpenAPIFilesAreCurrent (kyc) fails while they differ. --check writes nothing.
"""
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
KYC = ROOT / "b2b/kyc-service/kyc-go-chromedp/docs/openapi.json"
B2B = ROOT / "b2b/broker-api/internal/webui/assets/b2b-openapi.json"


def merged() -> tuple[dict, dict]:
    kyc = json.loads(KYC.read_text(encoding="utf-8"))
    b2b = json.loads(B2B.read_text(encoding="utf-8"))
    out = json.loads(json.dumps(b2b))
    paths = out.setdefault("paths", {})
    # kyc-api's description is the whole /v1/kyc/ set: a path, a method or a KYC* schema it no
    # longer has goes too. Adding and overwriting alone kept 42 paths of the own-app and native
    # routes Step 2b removed (known-issues #523, 2026-12-09).
    for path in [p for p in paths if p == "/v1/kyc" or p.startswith("/v1/kyc/")]:
        if path not in kyc["paths"]:
            del paths[path]
    for path, ops in kyc["paths"].items():
        paths[path] = ops
    schemas = out.setdefault("components", {}).setdefault("schemas", {})
    for name in [n for n in schemas if n.startswith("KYC") and n not in kyc["components"]["schemas"]]:
        del schemas[name]
    for name, schema in kyc["components"]["schemas"].items():
        schemas[name] = schema
    return b2b, out


def main() -> int:
    before, after = merged()
    if before == after:
        print("b2b-openapi.json already has every KYC operation")
        return 0
    if "--check" in sys.argv:
        print("b2b-openapi.json lacks KYC operations: run tools/dev/kyc_openapi_merge.py")
        return 1
    B2B.write_text(json.dumps(after, indent=2, ensure_ascii=False) + "\n", encoding="utf-8", newline="\n")
    print(f"wrote {B2B.relative_to(ROOT)}: {len(after['paths'])} paths")
    return 0


if __name__ == "__main__":
    sys.exit(main())
