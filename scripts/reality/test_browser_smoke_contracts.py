"""Execute the real smoke CLI against in-process, offline dependency fixtures.

The master supplies Node in its packet; no Puppeteer or Chrome install is needed.
Check D executes the actual packaged CLI and installer with isolated files and
request fixtures. These checks are offline regression evidence, not live proof.
"""

import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]
SMOKE = ROOT / "browser-test-real.js"
PACKAGED_CLI = ROOT / "packages" / "fabric-cell" / "bin" / "fabric-cell.js"
INSTALLER = ROOT / "packages" / "fabric-cell" / "install.js"
SOURCE_CONTRACT = ROOT / "scripts" / "reality" / "browser_source_contracts.cjs"
NODE = shutil.which("node") or shutil.which("nodejs")

PRELOAD = r'''
const fs = require('fs');
const path = require('path');
const Module = require('module');
const { EventEmitter } = require('events');
const fixture = process.env.SMOKE_FIXTURE;
const config = JSON.parse(fs.readFileSync(path.join(fixture, 'config.json'), 'utf8'));
const record = event => fs.appendFileSync(path.join(fixture, 'events.jsonl'), JSON.stringify(event) + '\n');
const settings = id => (config.checks || {})[id] || {};
if (config.accelerateTimeouts) {
  const realSetTimeout = global.setTimeout;
  global.setTimeout = (callback, delay, ...args) => realSetTimeout(callback, Math.min(delay, 30), ...args);
}

let active;
const page = {
  async setViewport() {
    if (config.viewportError) throw new Error('fixture viewport failure');
  },
  async goto(url) {
    active = url.endsWith('/install/') ? 'B' : 'A';
    const check = settings(active);
    record({ event: 'navigate', id: active });
    if (check.navigateError) throw new Error('fixture navigation failure');
    if (check.noResponse) return null;
    const code = check.status === undefined ? 200 : check.status;
    return { ok: () => code >= 200 && code < 300, status: () => code };
  },
  async evaluate() {
    const check = settings(active);
    if (check.body !== undefined) return check.body;
    return active === 'B' ? 'fixture install directory' : JSON.stringify({
      is_primary: check.primary === undefined ? true : check.primary,
      nodes: check.nodes === undefined ? 2 : check.nodes,
    });
  },
  async screenshot(options) {
    const check = settings(active);
    if (check.screenshotError) throw new Error('fixture screenshot failure');
    if (!check.missingScreenshot) fs.writeFileSync(options.path, check.emptyScreenshot ? '' : 'fixture screenshot');
  },
};
const browser = {
  async newPage() {
    if (config.newPageError) throw new Error('fixture page creation failure');
    return page;
  },
  async close() {
    record({ event: 'closed' });
    if (config.closeError) throw new Error('fixture cleanup failure');
  },
};
const puppeteer = {
  async launch() {
    record({ event: 'launch' });
    if (config.launchError) throw new Error('fixture launch failure');
    return browser;
  },
};

function transport(kind) {
  return {
    get(address, options, callback) {
      const url = String(address);
      const id = url.includes('/packages/') ? 'C' : kind === 'http' ? 'E' : 'F';
      const check = settings(id);
      record({ event: 'request', id });
      const request = new EventEmitter();
      request.destroy = error => {
        if (request.destroyed) return;
        request.destroyed = true;
        record({ event: 'destroyed', id });
        process.nextTick(() => request.emit('error', error));
      };
      process.nextTick(() => {
        if (check.hang) return;
        if (check.requestError) { request.emit('error', new Error('fixture request failure')); return; }
        if (check.timeout) { request.emit('timeout'); return; }
        const response = new EventEmitter();
        response.statusCode = check.status === undefined ? 200 : check.status;
        response.complete = false;
        callback(response);
        if (check.aborted) { response.emit('aborted'); return; }
        if (check.responseError) { response.emit('error', new Error('fixture response failure')); return; }
        if (check.prematureClose) { response.emit('close'); return; }
        const body = id === 'C' ? Buffer.alloc(check.size === undefined ? 7001 : check.size, 1) :
          Buffer.from(check.body === undefined ? JSON.stringify({ is_primary: check.primary === undefined ? true : check.primary }) : check.body);
        response.emit('data', body);
        response.complete = true;
        response.emit('end');
        response.emit('close');
      });
      return request;
    },
  };
}

const originalLoad = Module._load;
Module._load = function(name, parent, isMain) {
  if (name === 'puppeteer') {
    if (config.missingDriver) throw new Error('fixture missing Puppeteer');
    return puppeteer;
  }
  if (name === 'http') return transport('http');
  if (name === 'https') return transport('https');
  return originalLoad.call(this, name, parent, isMain);
};
'''

API_DRIVER = r'''
const fs = require('fs');
const path = require('path');
const { runSmokeTests } = require('./browser-test-real.js');
runSmokeTests({
  puppeteer: require('puppeteer'),
  http: require('http'),
  https: require('https'),
  fs,
  baseDir: __dirname,
  logger: console,
}).then(report => {
  fs.writeFileSync(path.join(__dirname, 'report.json'), JSON.stringify(report));
  process.exitCode = report.passed ? 0 : 1;
}).catch(error => { console.error(error); process.exitCode = 2; });
'''

IMPORT_DRIVER = r'''
const fs = require('fs');
const path = require('path');
const smoke = require('./browser-test-real.js');
if (typeof smoke.runSmokeTests !== 'function') throw new Error('Missing runner API');
if (fs.existsSync(path.join(__dirname, 'test-screenshots'))) throw new Error('Import started smoke work');
if (fs.existsSync(path.join(__dirname, 'events.jsonl'))) throw new Error('Import launched a browser or request');
'''


@unittest.skipUnless(NODE, "Master packet needs a Node runtime")
class BrowserSmokeContracts(unittest.TestCase):
    def run_smoke(self, *, config=None, source="current", driver="cli", cli_change=None, installer_change=None):
        with tempfile.TemporaryDirectory(prefix="smoke-contract-") as temporary:
            fixture_root = Path(temporary)
            (fixture_root / "browser-test-real.js").write_bytes(SMOKE.read_bytes())
            (fixture_root / "config.json").write_text(json.dumps(config or {}))
            (fixture_root / "preload.cjs").write_text(PRELOAD)
            helper = fixture_root / "scripts" / "reality" / "browser_source_contracts.cjs"
            helper.parent.mkdir(parents=True)
            helper.write_bytes(SOURCE_CONTRACT.read_bytes())
            if (config or {}).get("staleScreenshots"):
                screenshots = fixture_root / "test-screenshots"
                screenshots.mkdir()
                (screenshots / "01-cloudflare-health.png").write_bytes(b"stale screenshot")
                (screenshots / "02-cdn-directory.png").write_bytes(b"stale screenshot")
            if source != "missing":
                target = fixture_root / "packages" / "fabric-cell" / "bin" / "fabric-cell.js"
                target.parent.mkdir(parents=True)
                code = "" if source == "empty" else PACKAGED_CLI.read_text()
                if cli_change:
                    before, after = cli_change
                    self.assertIn(before, code, "Regression fixture no longer matches the shipped CLI")
                    code = code.replace(before, after, 1)
                target.write_text(code)
                installer_code = INSTALLER.read_text()
                if installer_change:
                    before, after = installer_change
                    self.assertIn(before, installer_code, "Regression fixture no longer matches the shipped installer")
                    installer_code = installer_code.replace(before, after, 1)
                (target.parent.parent / "install.js").write_text(installer_code)
            entry = fixture_root / "browser-test-real.js"
            if driver != "cli":
                entry = fixture_root / "driver.cjs"
                entry.write_text(API_DRIVER if driver == "api" else IMPORT_DRIVER)
            environment = os.environ.copy()
            environment["SMOKE_FIXTURE"] = str(fixture_root)
            result = subprocess.run([NODE, "--require", str(fixture_root / "preload.cjs"), str(entry)],
                                    cwd=fixture_root, env=environment, capture_output=True,
                                    text=True, timeout=8, check=False)
            events_path = fixture_root / "events.jsonl"
            events = [json.loads(line) for line in events_path.read_text().splitlines()] if events_path.exists() else []
            report_path = fixture_root / "report.json"
            report = json.loads(report_path.read_text()) if report_path.exists() else None
            return result, events, report

    def assert_failed_checks(self, result, *ids):
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertNotIn("ALL 6 TESTS PASSED", result.stdout)
        self.assertIn("SOME TESTS FAILED", result.stdout)
        verdict = result.stdout.split("FINAL VERDICT:")[-1]
        for check_id in ids:
            self.assertIn("- TEST " + check_id + ":", verdict)
        headings = [line for line in result.stdout.splitlines() if line.startswith("TEST ")]
        self.assertEqual([line[5] for line in headings], list("ABCDEF"))

    def test_successful_cli_exits_zero_and_closes_browser(self):
        result, events, _ = self.run_smoke()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("ALL 6 TESTS PASSED", result.stdout)
        self.assertEqual(sum(event["event"] == "closed" for event in events), 1)

    def test_each_required_check_can_fail_the_real_cli(self):
        cases = (("A", {"navigateError": True}), ("B", {"navigateError": True}),
                 ("C", {"size": 6000}), ("E", {"primary": False}), ("F", {"primary": False}))
        for check_id, settings in cases:
            with self.subTest(check=check_id):
                result, events, _ = self.run_smoke(config={"checks": {check_id: settings}})
                self.assert_failed_checks(result, check_id)
                self.assertEqual(sum(event["event"] == "closed" for event in events), 1)
        result, _, _ = self.run_smoke(source="empty")
        self.assert_failed_checks(result, "D")

    def test_packaged_behavior_accepts_formatting_changes(self):
        result, _, report = self.run_smoke(driver="api", cli_change=("function resolveCore(", "function /* formatting only */ resolveCore("))
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("Offline fixtures", report["results"][3]["details"])
        self.assertIn("no live resource proof", report["results"][3]["details"])

    def test_packaged_behavior_rejects_resolution_tls_and_cache_regressions(self):
        regressions = (
            {"cli_change": ("?443:9090", "?9090:9090")},
            {"cli_change": ("opts.rejectUnauthorized=true", "opts.rejectUnauthorized=false")},
            {"installer_change": ("fs.chmodSync(dest,0o755)", "void 0")},
        )
        for regression in regressions:
            with self.subTest(regression=regression):
                result, _, report = self.run_smoke(driver="api", **regression)
                self.assert_failed_checks(result, "D")
                self.assertEqual([item["passed"] for item in report["results"]], [True, True, True, False, True, True])

    def test_all_failures_are_retained_in_structured_report(self):
        config = {"checks": {"A": {"primary": False}, "B": {"status": 404},
                             "C": {"size": 1}, "E": {"status": 500}, "F": {"requestError": True}}}
        result, events, report = self.run_smoke(config=config, source="missing", driver="api")
        self.assert_failed_checks(result, *"ABCDEF")
        self.assertEqual([check["id"] for check in report["results"]], list("ABCDEF"))
        self.assertTrue(all(check["passed"] is False and check["details"] for check in report["results"]))
        self.assertFalse(report["passed"])
        self.assertIsNone(report["cleanupError"])
        self.assertIn({"event": "closed"}, events)

    def test_navigation_status_null_response_invalid_json_and_node_count(self):
        cases = (("A", {"status": 503}), ("B", {"status": 404}), ("A", {"noResponse": True}),
                 ("A", {"body": "not JSON"}), ("A", {"nodes": -1}), ("A", {"nodes": "2"}))
        for check_id, settings in cases:
            with self.subTest(check=check_id, settings=settings):
                result, _, _ = self.run_smoke(config={"checks": {check_id: settings}})
                self.assert_failed_checks(result, check_id)

    def test_tarball_status_and_strict_size_boundary(self):
        for settings in ({"size": 0}, {"size": 6000}, {"size": 8000, "status": 404}):
            with self.subTest(settings=settings):
                result, _, _ = self.run_smoke(config={"checks": {"C": settings}})
                self.assert_failed_checks(result, "C")
        result, _, _ = self.run_smoke(config={"checks": {"C": {"size": 6001}}})
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_request_response_abort_and_timeout_failures_are_aggregated(self):
        for check_id in "CEF":
            for failure in ("requestError", "responseError", "aborted", "prematureClose", "timeout", "hang"):
                with self.subTest(check=check_id, failure=failure):
                    config = {"checks": {check_id: {failure: True}}, "accelerateTimeouts": True}
                    result, events, _ = self.run_smoke(config=config)
                    self.assert_failed_checks(result, check_id)
                    if failure in ("timeout", "hang"):
                        self.assertIn({"event": "destroyed", "id": check_id}, events)

    def test_malformed_and_non_200_health_responses_fail(self):
        for check_id in "EF":
            for settings in ({"body": "{"}, {"body": "null"}, {"status": 503}):
                with self.subTest(check=check_id, settings=settings):
                    result, _, _ = self.run_smoke(config={"checks": {check_id: settings}})
                    self.assert_failed_checks(result, check_id)

    def test_oversized_health_response_is_failed_and_destroyed(self):
        for check_id in "EF":
            with self.subTest(check=check_id):
                result, events, _ = self.run_smoke(config={"checks": {check_id: {"body": "x" * (1024 * 1024 + 1)}}})
                self.assert_failed_checks(result, check_id)
                self.assertIn({"event": "destroyed", "id": check_id}, events)

    def test_screenshot_failure_missing_or_empty_artifact_fails_check(self):
        for check_id in "AB":
            for failure in ("screenshotError", "missingScreenshot", "emptyScreenshot"):
                with self.subTest(check=check_id, failure=failure):
                    result, _, _ = self.run_smoke(config={"checks": {check_id: {failure: True}}})
                    self.assert_failed_checks(result, check_id)

    def test_stale_screenshot_cannot_satisfy_missing_current_artifact(self):
        for check_id in "AB":
            with self.subTest(check=check_id):
                result, _, _ = self.run_smoke(config={"staleScreenshots": True, "checks": {check_id: {"missingScreenshot": True}}})
                self.assert_failed_checks(result, check_id)

    def test_setup_failure_keeps_other_required_checks_and_cleans_up(self):
        for failure in ("launchError", "newPageError", "viewportError"):
            with self.subTest(failure=failure):
                result, events, report = self.run_smoke(config={failure: True}, driver="api")
                self.assert_failed_checks(result, "A", "B")
                self.assertEqual([item["passed"] for item in report["results"]], [False, False, True, True, True, True])
                self.assertEqual(sum(event["event"] == "closed" for event in events), 0 if failure == "launchError" else 1)

    def test_missing_browser_dependency_is_aggregated(self):
        result, events, _ = self.run_smoke(config={"missingDriver": True})
        self.assert_failed_checks(result, "A", "B")
        self.assertFalse(any(event["event"] == "launch" for event in events))
        self.assertEqual([event["id"] for event in events if event["event"] == "request"], list("CEF"))

    def test_cleanup_failure_makes_cli_fail_after_six_successes(self):
        result, events, report = self.run_smoke(config={"closeError": True}, driver="api")
        self.assert_failed_checks(result)
        self.assertTrue(all(item["passed"] for item in report["results"]))
        self.assertFalse(report["passed"])
        self.assertIn("cleanup", report["cleanupError"])
        self.assertIn({"event": "closed"}, events)

    def test_import_exposes_runner_without_starting_work(self):
        result, events, _ = self.run_smoke(driver="import")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(events, [])


if __name__ == "__main__":
    unittest.main()
