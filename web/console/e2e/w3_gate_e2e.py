#!/usr/bin/env python3
"""
Tanpopo Wave W3 Exit Gate E2E Suite (TP-IMP-0094).

Runs against a real, unsigned `tanpopo` binary built from source
(no release-signature environment is configured: the console must
serve honestly from an unsigned build) behind the TLS proxy,
across Chromium, Firefox, and WebKit:

  - W3 surfaces (/overview, /extensions/marketplace,
    /extensions/installed, /notifications, plus the /setup wizard)
    audited with offline axe-core (WCAG 2.2 AA tags, 0 blocking
    violations) and strict 0-horizontal-overflow layout checks.
  - Six viewports (320/375/768/1024/1440/1920) per surface.
  - All 15 locales switched live in Chromium on the W3-owned
    surfaces (/notifications, /extensions/installed): the document
    lang must follow the selected locale, the <h1> must re-render,
    and layout must not overflow. (Catalog parity is enforced in
    Go by TestW3GateLocaleCatalogParity and the TypeScript AST
    enum-leak gate by `npm run check:i18n`; this leg proves the
    rendered result.)
  - Unsigned-package honesty at the installer layer is proven by
    TestW3GateUnsignedInstallHonesty (Go); this suite proves the
    unsigned binary itself serves the full console path.

Usage:
  python3 w3_gate_e2e.py [--binary PATH] [--browsers chromium,firefox,webkit]
                         [--report /tmp/w3gate-e2e-report.json]
Requires: npm ci --ignore-scripts in web/console (axe-core), and
Playwright browsers for the requested engines.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import subprocess
import sys
import tempfile
import threading
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))

import console_e2e as ce  # noqa: E402
from playwright.sync_api import sync_playwright  # noqa: E402

REPO_ROOT = ce.REPO_ROOT

W3_SURFACES = [
    "/overview",
    "/extensions/marketplace",
    "/extensions/installed",
    "/notifications",
]

VIEWPORTS = [
    (320, 700),
    (375, 812),
    (768, 1024),
    (1024, 768),
    (1440, 900),
    (1920, 1080),
]

# (code, nativeName) mirroring web/console/src/i18n/locales.ts.
LOCALES = [
    ("zh-Hans", "中文(简体)"),
    ("zh-Hant", "中文(繁體)"),
    ("de", "Deutsch"),
    ("en", "English"),
    ("es", "Español"),
    ("fr", "Français"),
    ("id", "Indonesia"),
    ("it", "Italiano"),
    ("ja", "日本語"),
    ("ko", "한국어"),
    ("pt", "Português"),
    ("ru", "Русский"),
    ("th", "ภาษาไทย"),
    ("tr", "Türkçe"),
    ("vi", "Tiếng Việt"),
]


def lang_base(code: str) -> str:
    return code.split("-")[0].lower()


def audit_surface(page: Any, https_base: str, route: str, browser_name: str,
                  width: int, height: int, results: list[dict[str, Any]],
                  failures: list[str]) -> None:
    label = f"{browser_name}-{width}"
    try:
        page.set_viewport_size({"width": width, "height": height})
        page.goto(f"{https_base}{route}", wait_until="networkidle")
        results.append(ce.run_axe_and_layout_audit(page, route, "light", label))
    except Exception as exc:  # collect every surface, verdict at end
        failures.append(f"[axe] {browser_name} {route} @{width}: {exc}")


def switch_locale(page: Any, native_name: str) -> None:
    lang_sel = page.locator(".tp-topbar-lang [role='combobox']").first
    lang_sel.click()
    page.get_by_role("option", name=native_name).first.click()
    page.wait_for_timeout(350)


def locale_sweep(page: Any, https_base: str, results: dict[str, Any],
                 failures: list[str]) -> None:
    page.set_viewport_size({"width": 1440, "height": 900})
    for code, native_name in LOCALES:
        entry: dict[str, Any] = {}
        try:
            switch_locale(page, native_name)
            for route in ("/notifications", "/extensions/installed"):
                page.goto(f"{https_base}{route}", wait_until="networkidle")
                page.wait_for_selector("h1", timeout=15000)
                layout = page.evaluate(
                    """() => ({
                        scrollWidth: document.documentElement.scrollWidth,
                        clientWidth: document.documentElement.clientWidth,
                        lang: document.documentElement.getAttribute('lang') || '',
                        h1: document.querySelector('h1')?.textContent?.trim() || '',
                    })"""
                )
                if layout["scrollWidth"] > layout["clientWidth"]:
                    raise AssertionError(
                        f"overflow {layout['scrollWidth']}>{layout['clientWidth']} at {route} locale={code}"
                    )
                if not layout["h1"]:
                    raise AssertionError(f"empty h1 at {route} locale={code}")
                if not layout["lang"].lower().startswith(lang_base(code)):
                    raise AssertionError(
                        f"document lang={layout['lang']!r} does not start with {lang_base(code)!r} at {route} locale={code}"
                    )
                entry[route] = {"lang": layout["lang"], "h1": layout["h1"]}
        except Exception as exc:
            failures.append(f"[locale] {code}: {exc}")
        results[code] = entry
    # Restore English for any downstream checks.
    try:
        switch_locale(page, "English")
    except Exception:
        pass


def main() -> int:
    parser = argparse.ArgumentParser(description="Run Tanpopo W3 gate Playwright E2E suite")
    parser.add_argument("--binary", default="", help="Path to prebuilt tanpopo binary (defaults to building into temp dir)")
    parser.add_argument("--browsers", default="chromium,firefox,webkit", help="Comma-separated browsers: chromium,firefox,webkit")
    parser.add_argument("--report", default="/tmp/w3gate-e2e-report.json", help="JSON report output path")
    args = parser.parse_args()

    if not ce.AXE_JS_PATH.exists():
        raise SystemExit(f"axe-core not found at {ce.AXE_JS_PATH}; run npm ci --ignore-scripts in web/console")

    requested_browsers = [b.strip() for b in args.browsers.split(",") if b.strip()]
    tmpdir = Path(tempfile.mkdtemp(prefix="tanpopo-w3gate-e2e-"))
    server_proc: subprocess.Popen[bytes] | None = None
    proxy_proc: subprocess.Popen[str] | None = None
    fake_llm_srv: ce._ThreadingHTTPServer | None = None
    failures: list[str] = []
    report: dict[str, Any] = {
        "browsers": {},
        "locales": {},
        "external_requests": [],
        "console_errors": [],
        "page_errors": [],
        "failures": failures,
    }

    try:
        env_build = os.environ.copy()
        env_build.setdefault("GOTOOLCHAIN", "go1.26.12")
        env_build["CGO_ENABLED"] = "0"

        # Unsigned binary by construction: plain `go build`, and no
        # TANPOPO_RELEASE_ROOT_PUBKEYS / TANPOPO_RELEASE_SIGNATURES_PATH
        # is configured below.
        bin_path = Path(args.binary) if args.binary else tmpdir / "tanpopo"
        if not args.binary:
            subprocess.run(["go", "build", "-o", str(bin_path), "./cmd/tanpopo"],
                           cwd=str(REPO_ROOT), env=env_build, check=True)
        report["binary_sha256"] = hashlib.sha256(bin_path.read_bytes()).hexdigest()
        try:
            report["git_sha"] = subprocess.run(
                ["git", "rev-parse", "HEAD"], cwd=str(REPO_ROOT),
                capture_output=True, text=True, check=True).stdout.strip()
        except Exception:
            report["git_sha"] = "unknown"

        tlsproxy_bin = tmpdir / "tlsproxy"
        subprocess.run(["go", "build", "-o", str(tlsproxy_bin), "./web/console/e2e/tlsproxy"],
                       cwd=str(REPO_ROOT), env=env_build, check=True)

        data_dir = tmpdir / "data"
        data_dir.mkdir(parents=True, exist_ok=True)
        boot_file = data_dir / "bootstrap.token"

        fake_port = ce.free_port()
        fake_llm_srv = ce._ThreadingHTTPServer(("127.0.0.1", fake_port), ce._FakeLLMHandler)
        threading.Thread(target=fake_llm_srv.serve_forever, daemon=True).start()
        fake_llm_url = f"http://127.0.0.1:{fake_port}/v1"

        http_port = ce.free_port()
        tls_port = ce.free_port()
        env_srv = os.environ.copy()
        env_srv["TANPOPO_DATA_DIR"] = str(data_dir)
        env_srv["TANPOPO_DB_PATH"] = str(data_dir / "tanpopo.db")
        env_srv["TANPOPO_BOOTSTRAP_TOKEN_FILE"] = str(boot_file)
        env_srv["TANPOPO_MASTER_KEY"] = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
        env_srv["TANPOPO_ALLOWED_ORIGINS"] = f"https://127.0.0.1:{tls_port}"
        env_srv["TANPOPO_METRICS_LISTEN"] = "127.0.0.1:0"
        env_srv.pop("TANPOPO_RELEASE_ROOT_PUBKEYS", None)
        env_srv.pop("TANPOPO_RELEASE_SIGNATURES_PATH", None)

        server_log = open(tmpdir / "tanpopo.log", "wb")
        server_proc = subprocess.Popen(
            [str(bin_path), "serve", "--listen", f"127.0.0.1:{http_port}", "--offline=true", "--multi-org=true"],
            cwd=str(REPO_ROOT), env=env_srv, stdout=server_log, stderr=subprocess.STDOUT,
        )
        ce.wait_for_http_ready(f"http://127.0.0.1:{http_port}")
        bootstrap_token = ce.wait_for_file_nonempty(boot_file)

        proxy_log = open(tmpdir / "tlsproxy.log", "w", encoding="utf-8")
        proxy_proc = subprocess.Popen(
            [str(tlsproxy_bin), "--listen", f"127.0.0.1:{tls_port}", "--target", f"http://127.0.0.1:{http_port}"],
            stdout=subprocess.PIPE, stderr=proxy_log, text=True,
        )
        assert proxy_proc.stdout is not None
        ready_line = proxy_proc.stdout.readline().strip()
        if not ready_line.startswith("READY https://"):
            raise RuntimeError(f"tlsproxy failed to start: {ready_line!r}")
        https_base = ready_line.removeprefix("READY ").strip().split()[0]
        report["https_base"] = https_base

        owner_email = "owner-w3gate@tanpopo.example"
        owner_pw = "TanpopoW3Gate!Strong#2026"
        external_urls: list[str] = report["external_requests"]
        console_errors: list[str] = report["console_errors"]
        page_errors: list[str] = report["page_errors"]

        with sync_playwright() as p:
            setup_done = False
            for bname in requested_browsers:
                print(f"[w3gate-e2e] starting browser={bname}", flush=True)
                browser = getattr(p, bname).launch(headless=True)
                b_summary: dict[str, Any] = {"audits": []}
                report["browsers"][bname] = b_summary
                try:
                    context = browser.new_context(ignore_https_errors=True)
                    ce.attach_airgap_and_error_guards(context, external_urls, console_errors, page_errors)
                    page = context.new_page()
                    if not setup_done:
                        # First browser runs the guided setup wizard
                        # (which axe-audits /setup steps 0..3 itself).
                        ce.complete_setup_wizard(page, https_base, bootstrap_token,
                                                 owner_email, owner_pw, fake_llm_url)
                        setup_done = True
                        b_summary["setup_wizard"] = True
                    else:
                        ce.sign_in_and_verify_https_reload(page, https_base, owner_email, owner_pw, bname)

                    for route in W3_SURFACES:
                        for width, height in VIEWPORTS:
                            audit_surface(page, https_base, route, bname, width, height,
                                          b_summary["audits"], failures)

                    if bname == "chromium":
                        page.set_viewport_size({"width": 1440, "height": 900})
                        page.goto(f"{https_base}/notifications", wait_until="networkidle")
                        page.wait_for_selector("h1", timeout=15000)
                        locale_sweep(page, https_base, report["locales"], failures)
                        # English restored: re-audit one surface as a
                        # post-sweep control.
                        audit_surface(page, https_base, "/notifications", bname, 1440, 900,
                                      b_summary["audits"], failures)
                    context.close()
                except Exception as exc:
                    failures.append(f"[browser] {bname}: {exc}")
                finally:
                    browser.close()
    finally:
        if fake_llm_srv is not None:
            fake_llm_srv.shutdown()
        if proxy_proc is not None:
            try:
                proxy_proc.terminate()
                proxy_proc.wait(timeout=5)
            except Exception:
                proxy_proc.kill()
        if server_proc is not None:
            try:
                server_proc.terminate()
                server_proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                server_proc.kill()
        Path(args.report).write_text(json.dumps(report, indent=2, ensure_ascii=False), encoding="utf-8")

    # Denial oracle for the recorded airgap/error lists (mirrors the
    # parent suite's assertions): a run with external requests,
    # page errors, or real console errors can never PASS. The sole
    # filtered noise is Chromium's meta-CSP frame-ancestors warning
    # (delivered via <meta> it is ignored by spec); every other
    # console error — including 5xx responses and failed requests
    # collected into the same list — still denies.
    if report["external_requests"]:
        failures.append(f"[airgap] external requests detected: {report['external_requests']}")
    # Chromium: "ignored when delivered via a <meta> element";
    # Firefox: "ignored when delivered via an HTML meta element".
    csp_noise = [e for e in report["console_errors"] if "frame-ancestors" in e and "ignored when delivered via" in e]
    real_console_errors = [e for e in report["console_errors"] if e not in csp_noise]
    if real_console_errors or report["page_errors"]:
        failures.append(
            f"[runtime-errors] console={real_console_errors} page={report['page_errors']} "
            f"(filtered {len(csp_noise)} meta-CSP warnings)"
        )

    if failures:
        print(f"[w3gate-e2e] FAIL ({len(failures)} failures; report={args.report})", flush=True)
        for failure in failures[:30]:
            print(f"  - {failure}", flush=True)
        return 1
    total_audits = sum(len(b.get("audits", [])) for b in report["browsers"].values())
    print(f"[w3gate-e2e] PASS audits={total_audits} locales={len(report['locales'])} report={args.report}", flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
