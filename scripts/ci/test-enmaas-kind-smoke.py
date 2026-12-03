#!/usr/bin/env python3
"""Exercise the smoke script with disposable, offline command fixtures."""

import hashlib
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest

TEST_SCRIPT = Path(__file__).resolve()
SCRIPT = TEST_SCRIPT.with_name("enmaas-kind-smoke.sh")
PINS = json.loads(SCRIPT.with_name("enmaas-kind-images.json").read_text())
CASE = os.environ.get("SMOKE_FIXTURE_CASE")
CONTAINER = "c" * 64
MARKER = "enmaas-egress-control"
PROBE_IP = "10.244.0.8"
PEER_IP = "172.19.0.9"
REJECT_CHAIN = "ENMAAS_SMOKE_EGRESS"


def pod_list():
    for component, pin in PINS.items():
        image = pin["amd64_manifest_digest"]
        if component == "praxis":
            if CASE in {"index-only", "runtime-config", "wrong-runtime-id"}:
                image = pin["requested"].split("@")[1]
            if CASE == "wrong-image":
                image = "sha256:" + "0" * 64
            if CASE == "missing-image":
                image = ""
        hook = component == "test"
        yield {
            "metadata": {"labels": {"app.kubernetes.io/component": component}},
            "spec": {"containers": [{"image": pin["requested"]}]},
            "status": {
                "phase": "Succeeded" if hook else "Running",
                "containerStatuses": [{
                    "imageID": image, "containerID": "containerd://" + CONTAINER,
                    "ready": not hook, "state": {"terminated": {"exitCode": 0}} if hook else {},
                }],
            },
        }


def mock_command(command, args):
    work = Path(os.environ["SMOKE_WORK"])
    cluster = os.environ["KIND_EXPERIMENTAL_DOCKER_NETWORK"]
    if command == "timeout":
        os.setpgid(0, 0)
        os.execvp(args[2], args[2:])
    if command == "uname":
        print({"-s": "Linux", "-m": "x86_64"}[args[0]])
    elif command == "git":
        if args[0] == "rev-parse":
            print("488e3115ef16cda777a805227c2baaa155fec703")
        elif "rev-parse" in args:
            print("a7a0855b79cdbad49b7a9fb3c6e3b38989f506f6")
        else:
            assert any(word in args for word in ("init", "fetch", "checkout")), args
    elif command == "helm":
        if args[0] == "version":
            print("v3.18.5")
        elif args[:2] == ["show", "chart"]:
            print("version: 0.2.0")
        elif "install" in args and CASE == "cancel-install":
            (work / "install-started").touch()
            time.sleep(30)
        else:
            assert "install" in args or "test" in args, args
    elif command == "kind":
        if args[:2] == ["create", "cluster"]:
            (work / "mock-cluster").touch()
        elif args[:2] == ["delete", "cluster"] and CASE != "cluster-cleanup":
            (work / "mock-cluster").unlink(missing_ok=True)
        elif args == ["get", "clusters"]:
            if (work / "mock-cluster").exists():
                print(cluster)
        elif args[:2] == ["get", "nodes"]:
            print(cluster + "-control-plane")
        else:
            raise SystemExit(1)
    elif command == "docker":
        if "inspect" in args and "crictl" not in args:
            print(PEER_IP)
        elif "inspect" in args and "crictl" in args:
            config = PINS["praxis"]["config_digest"]
            if CASE == "index-only":
                config = PINS["praxis"]["requested"].split("@")[1]
            status_id = "a" * 64 if CASE == "wrong-runtime-id" else CONTAINER
            print(json.dumps({"status": {"id": status_id}, "info": {"config": {"image": {"image": config}}}}))
        elif "-I" in args:
            assert args[args.index("-I") + 1:] == [
                "FORWARD", "1", "-s", "10.244.0.0/24", "!", "-d", "192.0.2.0/24",
                "-p", "tcp", "--dport", "443", "-j", REJECT_CHAIN,
            ], args
            (work / "mock-filter").touch()
        elif "-A" in args:
            assert args[args.index("-A") + 1] == REJECT_CHAIN, args
            rule = args[args.index("-A") + 2:]
            rejection = ["-j", "REJECT", "--reject-with", "tcp-reset"]
            assert rule == ["-p", "tcp", *rejection] or rule == [
                "-s", PROBE_IP, "-d", PEER_IP, "-p", "tcp", "--dport", "443",
                "-m", "comment", "--comment", cluster, *rejection,
            ], args
        elif "-nvxL" in args:
            if args[-1] == "FORWARD":
                # Unrelated traffic has already hit the broad rule. The measured pod
                # connection fails separately and contributes no packets to its rule.
                packets = int(CASE == "unrelated-counter" or (work / "mock-probe-hit").exists())
            else:
                assert args[-1] == REJECT_CHAIN, args
                packets = int(CASE == "stale-probe-counter" or (work / "mock-probe-hit").exists())
            print(f"{packets} {packets * 60} REJECT /* {cluster} */")
        elif "curl" in args:
            print(MARKER)
        else:
            assert any(word in args for word in ("run", "-C", "-N", "rm", "ls", "ps")), args
    elif command == "kubectl":
        assert args[:4] == ["--context", "kind-" + cluster, "--namespace", "enmaas"], args
        if "port-forward" in args:
            print("Forwarding from 127.0.0.1:12345 -> 8080", flush=True)
            time.sleep(30)
        elif "view" in args:
            print("https://127.0.0.1:12346")
        elif "nodes" in args:
            print('{"items":[{"spec":{"podCIDRs":["10.244.0.0/24"]},'
                  '"status":{"nodeInfo":{"architecture":"amd64"},"conditions":[{"type":"Ready","status":"True"}]}}]}')
        elif "pvc" in args:
            print('{"status":{"phase":"Bound","capacity":{"storage":"2Gi"},"accessModes":["ReadWriteOnce"]}}')
        elif "pods" in args:
            print(json.dumps({"items": list(pod_list())}))
        elif "get" in args and "pod" in args:
            assert "enmaas-egress-probe" in args
            print(PROBE_IP)
        elif "curl" in args:
            if CASE == "unreachable-control":
                raise SystemExit(7)
            if (work / "mock-filter").exists() and CASE != "unblocked-control":
                if CASE not in {"no-rule-hit", "unrelated-counter", "stale-probe-counter"}:
                    (work / "mock-probe-hit").touch()
                raise SystemExit(7)
            print(MARKER)
        else:
            assert any(word in args for word in ("create", "run", "wait", "delete", "rollout")), args
    elif command == "sha256sum":
        os.execvp("shasum", ["shasum", "-a", "256", *args])
    elif command == "rm":
        if CASE == "scratch-cleanup" and args == ["-rf", "--", str(work)]:
            raise SystemExit(1)
        os.execv("/bin/rm", ["rm", *args])
    else:
        raise AssertionError(command)


class SmokeTests(unittest.TestCase):
    def prepare(self, case):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = Path(temp.name)
        work = root / "enmaas-kind.Abc12345"
        tools = work / "bin"
        tools.mkdir(parents=True)
        # Invoke the same command fixture under each tool name. The wrapper
        # also leaves the tool and context visible to the forward PID check.
        for name in ("timeout", "uname", "git", "helm", "kind", "docker", "kubectl", "rm"):
            (tools / name).symlink_to(TEST_SCRIPT)
        if sys.platform == "darwin":
            (tools / "sha256sum").symlink_to(TEST_SCRIPT)
        candidate = root / "candidate"
        original = '#!/bin/sh\ncase "$1" in --version) echo "enmaas version fixture";; *) echo "Status: ok";; esac\n'
        candidate.write_text(original)
        candidate.chmod(0o700)
        digest = hashlib.sha256(candidate.read_bytes()).hexdigest()
        invoked = root / "candidate-invoked"
        if case == "replacement":
            candidate.write_text(original.replace("case", f'touch "{invoked}"\ncase', 1))
        if case == "changed-during-ready":
            candidate.write_text(original.replace('case', '[ "$5" != ready ] || echo "# changed" >> "$0"\ncase', 1))
            digest = hashlib.sha256(candidate.read_bytes()).hexdigest()
        summary = root / "summary"
        if case == "summary-write":
            summary.mkdir()
        env = dict(os.environ, RUNNER_TEMP=str(root), SMOKE_WORK=str(work), GITHUB_STEP_SUMMARY=str(summary),
                   SMOKE_FIXTURE_CASE=case)
        command = ["bash", str(SCRIPT)]
        return work, invoked, env, command + ["cleanup"], command + ["smoke", str(candidate), "fixture", digest]

    def run_fixture(self, case):
        work, invoked, env, cleanup, smoke = self.prepare(case)
        smoke_result = subprocess.run(smoke, env=env, capture_output=True, text=True, timeout=20)
        cleanup_result = subprocess.run(cleanup, env=env, capture_output=True, text=True, timeout=20)
        self.assertFalse(invoked.exists(), "the changed same-version candidate was executed")
        self.assertEqual(work.exists(), case == "scratch-cleanup")
        return smoke_result, cleanup_result

    def test_identity_and_candidate(self):
        for case, success in [
            ("normal", True), ("runtime-config", True), ("index-only", False),
            ("wrong-runtime-id", False), ("wrong-image", False), ("missing-image", False), ("replacement", False),
        ]:
            with self.subTest(case=case):
                smoke, cleanup = self.run_fixture(case)
                self.assertEqual(smoke.returncode == 0, success, smoke.stderr + cleanup.stdout)
                self.assertEqual(cleanup.returncode, 0, cleanup.stderr + cleanup.stdout)
                if success:
                    self.assertIn("Loopback port-forward stopped.", cleanup.stdout)
                else:
                    stage = "candidate checksum verification" if case == "replacement" else "runtime image verification"
                    self.assertIn("Smoke failed during " + stage, cleanup.stdout)

    def test_post_smoke_checksum(self):
        smoke, cleanup = self.run_fixture("changed-during-ready")
        self.assertNotEqual(smoke.returncode, 0)
        self.assertEqual(cleanup.returncode, 0)
        self.assertIn("CLI ready passed.", cleanup.stdout)
        self.assertIn("Smoke failed during post-smoke checksum verification", cleanup.stdout)

    def test_egress_requires_reachability_denial_and_rule_hit(self):
        for case in ("unreachable-control", "unblocked-control", "no-rule-hit"):
            with self.subTest(case=case):
                smoke, cleanup = self.run_fixture(case)
                self.assertNotEqual(smoke.returncode, 0)
                self.assertIn("Smoke failed during provider egress", cleanup.stdout)
                self.assertEqual(cleanup.returncode, 0, cleanup.stderr + cleanup.stdout)

    def test_egress_requires_a_fresh_probe_specific_rule_hit(self):
        for case in ("unrelated-counter", "stale-probe-counter"):
            with self.subTest(case=case):
                smoke, cleanup = self.run_fixture(case)
                self.assertNotEqual(smoke.returncode, 0, cleanup.stdout)
                self.assertIn("Smoke failed during provider egress denial", cleanup.stdout)
                self.assertEqual(cleanup.returncode, 0, cleanup.stderr + cleanup.stdout)

    def test_cleanup_reports_local_summary_write(self):
        work, _, env, cleanup, _ = self.prepare("normal")
        (work / "summary").write_text("fixture cleanup receipt\n")
        result = subprocess.run(cleanup, env=env, capture_output=True, text=True, timeout=15)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("Local GitHub Actions job summary written.", result.stdout)
        self.assertIn("fixture cleanup receipt", Path(env["GITHUB_STEP_SUMMARY"]).read_text())

    def test_cleanup_failures(self):
        for case, diagnostic in [
            ("cluster-cleanup", "cluster removal could not be verified"),
            ("scratch-cleanup", "Private-file removal could not be verified"),
            ("summary-write", "Could not write the local GitHub Actions job summary."),
        ]:
            with self.subTest(case=case):
                smoke, cleanup = self.run_fixture(case)
                self.assertEqual(smoke.returncode, 0, smoke.stderr)
                self.assertNotEqual(cleanup.returncode, 0)
                self.assertIn(diagnostic, cleanup.stdout + cleanup.stderr)

    def test_cancel_blocking_helm_install(self):
        work, _, env, cleanup, smoke = self.prepare("cancel-install")
        with subprocess.Popen(smoke, env=env, start_new_session=True) as process:
            try:
                deadline = time.monotonic() + 10
                while not (work / "install-started").exists():
                    self.assertIsNone(process.poll())
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(0.05)
                process.send_signal(signal.SIGTERM)
                self.assertEqual(process.wait(timeout=5), 143)
            finally:
                if process.poll() is None:
                    process.kill()
        result = subprocess.run(cleanup, env=env, capture_output=True, text=True, timeout=15)
        self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
        self.assertIn("backend deployment (exit 143)", result.stdout)
        self.assertIn("cluster removal verified", result.stdout)


if __name__ == "__main__":
    tool = Path(sys.argv[0]).name
    if tool == TEST_SCRIPT.name:
        unittest.main()
    else:
        mock_command(tool, sys.argv[1:])
