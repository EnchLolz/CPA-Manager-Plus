#!/usr/bin/env python3
"""Real Docker Full-mode integration proof for `cpamp export-cpa-management-key`.

Verifies end-to-end against a real single-container CPAMP v2 `full` image:
  1. Fresh New Managed initialization (built-in CPA v8.1.29 started and ready).
  2. Refusal while Manager Server is running (live process lock held).
  3. Offline read-only export after `docker stop`, mounting `/data:ro`:
     - `--output <path>`: creates nested parent dir (0700) and key file (0600),
       refuses overwriting an existing target, leaks no key to stdout/stderr.
     - `--stdout`: emits exact raw `<key>\\n` on stdout and nothing on stderr,
       matching the `--output` file byte-for-byte.
  4. Byte-for-byte immutability of `/data` (`usage.sqlite`, `data.key`,
     `usage.sqlite.manager.lock`, and any WAL/SHM sidecars) across offline export.
  5. Container restart succeeds cleanly and the exported key authenticates the
     real running built-in CPA v8 Management API (`GET /v8/management/config`
     returns 200 with exported key and 401 with an invalid key).
"""
import argparse
import base64
import json
import os
import pathlib
import re
import secrets
import subprocess
import sys
import time
import urllib.error
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[2]
HEX64_RE = re.compile(r"^[0-9a-f]{64}$")


def run_cmd(*args, check=True, env=None, input_text=None, redact_args=False):
    proc = subprocess.run(
        args,
        input=input_text,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        env=env,
    )
    if check and proc.returncode != 0:
        cmd_desc = "<redacted-command>" if redact_args else " ".join(args)
        out_detail = "<redacted>" if redact_args else proc.stdout
        raise RuntimeError(
            f"command failed ({proc.returncode}): {cmd_desc}\n"
            f"stdout:\n{out_detail}\nstderr:\n{proc.stderr}"
        )
    return proc


def http_json(url, method="GET", body=None, token=None, scheme="Bearer"):
    headers = {}
    data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    if token is not None:
        headers["Authorization"] = f"{scheme} {token}"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    try:
        with opener.open(req, timeout=15) as resp:
            raw = resp.read().decode("utf-8", errors="replace")
            try:
                parsed = json.loads(raw) if raw.strip() else None
            except json.JSONDecodeError:
                parsed = raw
            return resp.status, parsed
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", errors="replace")
        try:
            parsed = json.loads(raw) if raw.strip() else None
        except json.JSONDecodeError:
            parsed = raw
        return exc.code, parsed


def wait_for(predicate, description, timeout_s=90, interval_s=0.5):
    deadline = time.monotonic() + timeout_s
    last_err = None
    while time.monotonic() < deadline:
        try:
            value = predicate()
            if value:
                return value
        except Exception as exc:  # noqa: BLE001
            last_err = exc
        time.sleep(interval_s)
    raise RuntimeError(f"timed out waiting for {description}; last_err={last_err}")


def read_runtime_status(container):
    script = r"""
set -eu
token="$(cat /data/runtime-secret/token)"
wget -qO- --header="Authorization: Bearer ${token}" --header="X-CPAMP-Runtime-Features: active-gateway-artifact-v1" http://127.0.0.1:9081/v1/runtime/status
"""
    proc = run_cmd("docker", "exec", container, "sh", "-ec", script)
    return json.loads(proc.stdout)


def check_cpa_management_api(container, key):
    # Pass key via stdin rather than CLI arguments/env flags so it never appears
    # in host Docker client argv or command-failure diagnostics.
    script = r"""
set -eu
IFS= read -r CHECK_KEY
url="http://127.0.0.1:8317/v8/management/config"
body="$(wget -S -O - --header="Authorization: Bearer ${CHECK_KEY}" "$url" 2>/tmp/cpa_hdr || true)"
code="$(awk '/^  HTTP\//{c=$2} END{print c+0}' /tmp/cpa_hdr)"
rm -f /tmp/cpa_hdr
printf '%s\n%s' "$code" "$body"
"""
    proc = run_cmd(
        "docker",
        "exec",
        "-i",
        container,
        "sh",
        "-ec",
        script,
        input_text=key + "\n",
        redact_args=True,
    )
    lines = proc.stdout.split("\n", 1)
    code = int(lines[0].strip())
    body = lines[1] if len(lines) > 1 else ""
    return code, body


def snapshot_data_volume(image, volume):
    script = r"""
set -eu
cd /data
for f in usage.sqlite usage.sqlite-wal usage.sqlite-shm usage.sqlite-journal usage.sqlite.manager.lock data.key; do
  if [ -e "$f" ]; then
    printf '%s ' "$f"
    stat -c '%u:%g:%a:%s' "$f" | tr '\n' ' '
    sha256sum "$f"
  fi
done
ls -1A /data | sort
"""
    proc = run_cmd(
        "docker",
        "run",
        "--rm",
        "--network",
        "none",
        "--entrypoint",
        "sh",
        "-v",
        f"{volume}:/data:ro",
        image,
        "-ec",
        script,
    )
    return proc.stdout


def main():
    parser = argparse.ArgumentParser(description="Docker Full-mode proof for export-cpa-management-key")
    parser.add_argument("--image", default="", help="Pre-built CPAMP full image tag (builds from repo Dockerfile if omitted)")
    args = parser.parse_args()

    suffix = secrets.token_hex(4)
    image = args.image or f"cpamp-export-proof:{suffix}"
    built_image = not bool(args.image)
    container = f"cpamp-export-proof-{suffix}"
    data_vol = f"cpamp-export-data-{suffix}"
    export_vol = f"cpamp-export-out-{suffix}"

    if built_image:
        commit = run_cmd("git", "-C", str(ROOT), "rev-parse", "HEAD").stdout.strip()
        print(f"[1/7] Building Docker full image {image} from {ROOT} ...", flush=True)
        run_cmd(
            "docker",
            "build",
            "--target",
            "full",
            "--build-arg",
            "VERSION=dev",
            "--build-arg",
            f"SOURCE_COMMIT={commit}",
            "-t",
            image,
            str(ROOT),
        )
    else:
        print(f"[1/7] Using pre-built Docker full image {image}", flush=True)

    try:
        run_cmd("docker", "volume", "create", data_vol)
        run_cmd("docker", "volume", "create", export_vol)
        # Prepare volumes owned by 10002:10002 (unprivileged cpamp-manager).
        run_cmd(
            "docker",
            "run",
            "--rm",
            "--network",
            "none",
            "--entrypoint",
            "sh",
            "-v",
            f"{data_vol}:/data",
            "-v",
            f"{export_vol}:/export",
            image,
            "-ec",
            "chown 10002:10002 /data /export && chmod 0750 /data && chmod 0700 /export",
        )

        print("[2/7] Initializing Fresh store and starting single-container CPAMP v2 full instance ...", flush=True)
        init_out = run_cmd(
            "docker",
            "run",
            "--rm",
            "--network",
            "none",
            "-u",
            "10002:10002",
            "--entrypoint",
            "cpamp",
            "-v",
            f"{data_vol}:/data",
            image,
            "initialize",
        ).stdout.strip()
        assert "#handoff=" in init_out, f"unexpected initialize output: {init_out}"
        payload = init_out.split("#handoff=", 1)[1].strip().splitlines()[0]
        handoff = json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))

        run_cmd(
            "docker",
            "run",
            "-d",
            "--name",
            container,
            "-p",
            "127.0.0.1:0:18317",
            "-v",
            f"{data_vol}:/data",
            "--stop-timeout",
            "150",
            "-e",
            "CPAMP_UPDATE_CHECK_ENABLED=false",
            image,
        )

        host_port = run_cmd("docker", "port", container, "18317/tcp").stdout.strip().splitlines()[0].rsplit(":", 1)[1]
        origin = f"http://127.0.0.1:{host_port}"

        wait_for(
            lambda: http_json(f"{origin}/.well-known/cpamp-bootstrap")[0] == 200,
            "bootstrap discovery endpoint",
            timeout_s=90,
        )
        wait_for(
            lambda: read_runtime_status(container).get("activeGatewayArtifact", {}).get("artifactId"),
            "embedded runtime supervisor status",
            timeout_s=60,
        )

        print("[3/7] Completing Fresh New Managed setup ...", flush=True)
        bs_api = f"{origin}/.well-known/cpamp-bootstrap/api/v2/"
        code, session = http_json(
            bs_api + "claim/exchange",
            method="POST",
            body={k: handoff[k] for k in ("identity", "claimGeneration", "token")},
        )
        assert code == 200, f"claim/exchange failed: {code} {session}"
        session_token = session["token"]

        code, gen = http_json(bs_api + "admin/generate", method="POST", body={}, token=session_token, scheme="Fresh")
        assert code == 200, f"admin/generate failed: {code} {gen}"
        admin_key = gen["key"]

        code, committed_admin = http_json(
            bs_api + "admin/commit",
            method="POST",
            body={"identity": handoff["identity"], "commitId": secrets.token_hex(16), "key": admin_key},
            token=session_token,
            scheme="Fresh",
        )
        assert code == 200, f"admin/commit failed: {code} {committed_admin}"

        code, prep = http_json(
            bs_api + "routing/prepare",
            method="POST",
            body={"identity": handoff["identity"], "target": "/control", "inferenceTarget": "/infer"},
            token=session_token,
            scheme="Fresh",
        )
        assert code == 200, f"routing/prepare failed: {code} {prep}"

        code, operation = http_json(
            bs_api + "routing/activate",
            method="POST",
            body={"identity": handoff["identity"]},
            token=session_token,
            scheme="Fresh",
        )
        assert code == 200, f"routing/activate failed: {code} {operation}"

        rt = read_runtime_status(container)
        strategy_target = {
            "expectedRuntimeIdentity": rt["runtimeIdentity"],
            "expectedRuntimeGeneration": rt["runtimeGeneration"],
            "expectedArtifactId": rt["activeGatewayArtifact"]["artifactId"],
        }
        api_base = f"{origin}/control/api/v2/"
        for _ in range(6):
            code, operation = http_json(
                api_base + "strategy",
                method="POST",
                body={
                    "identity": operation["identity"],
                    "expectedRevision": operation["revision"],
                    "strategy": "new_managed",
                    **strategy_target,
                },
                token=admin_key,
            )
            assert code == 200, f"strategy new_managed failed: {code} {operation}"
            if operation.get("strategy", {}).get("stage") == "committed":
                break
            time.sleep(0.5)
        assert operation["strategy"]["stage"] == "committed", f"strategy not committed: {operation}"

        wait_for(
            lambda: read_runtime_status(container).get("state") == "ready",
            "embedded CPA ready after New Managed commit",
            timeout_s=90,
        )

        print("[4/7] Verifying refusal while Manager Server is running ...", flush=True)
        live_proc = run_cmd(
            "docker",
            "exec",
            "-u",
            "10002:10002",
            container,
            "cpamp",
            "export-cpa-management-key",
            "--stdout",
            check=False,
        )
        assert live_proc.returncode != 0, "expected non-zero exit while service is running"
        assert live_proc.stdout == "", f"expected empty stdout on running-lock refusal, got: {live_proc.stdout!r}"
        assert "stop Manager Server and retry" in live_proc.stderr, f"unexpected running-lock stderr: {live_proc.stderr}"

        print("[5/7] Stopping container and verifying read-only offline export (--output and --stdout) ...", flush=True)
        run_cmd("docker", "stop", "-t", "150", container)
        before_snap = snapshot_data_volume(image, data_vol)

        # 5a. --output with /data mounted READ-ONLY (:ro) into a nested directory
        out_proc = run_cmd(
            "docker",
            "run",
            "--rm",
            "--network",
            "none",
            "-u",
            "10002:10002",
            "--entrypoint",
            "cpamp",
            "-v",
            f"{data_vol}:/data:ro",
            "-v",
            f"{export_vol}:/export",
            image,
            "export-cpa-management-key",
            "--output",
            "/export/private/cpa-management-key.txt",
        )
        assert out_proc.stderr == "", f"unexpected stderr on --output outside /data: {out_proc.stderr!r}"

        # Inspect file metadata and read exported key from export volume
        meta_proc = run_cmd(
            "docker",
            "run",
            "--rm",
            "--network",
            "none",
            "-u",
            "10002:10002",
            "--entrypoint",
            "sh",
            "-v",
            f"{export_vol}:/export:ro",
            image,
            "-ec",
            "stat -c '%u:%g:%a' /export/private && stat -c '%u:%g:%a' /export/private/cpa-management-key.txt && cat /export/private/cpa-management-key.txt",
        )
        meta_lines = meta_proc.stdout.splitlines()
        assert meta_lines[0] == "10002:10002:700", f"unexpected parent dir mode/owner: {meta_lines[0]}"
        assert meta_lines[1] == "10002:10002:600", f"unexpected file mode/owner: {meta_lines[1]}"
        file_key = meta_lines[2].strip()
        assert HEX64_RE.match(file_key), "exported key from --output is not a 64-char hex Managed key"
        assert file_key not in out_proc.stdout, "plaintext key leaked into --output stdout"

        # 5b. Re-running --output onto the same existing file must fail without overwriting
        overwrite_proc = run_cmd(
            "docker",
            "run",
            "--rm",
            "--network",
            "none",
            "-u",
            "10002:10002",
            "--entrypoint",
            "cpamp",
            "-v",
            f"{data_vol}:/data:ro",
            "-v",
            f"{export_vol}:/export",
            image,
            "export-cpa-management-key",
            "--output",
            "/export/private/cpa-management-key.txt",
            check=False,
        )
        assert overwrite_proc.returncode != 0, "expected refusal to overwrite existing --output file"
        assert "already exists" in overwrite_proc.stderr, f"unexpected overwrite stderr: {overwrite_proc.stderr}"

        # 5c. --stdout with /data mounted READ-ONLY (:ro)
        stdout_proc = run_cmd(
            "docker",
            "run",
            "--rm",
            "--network",
            "none",
            "-u",
            "10002:10002",
            "--entrypoint",
            "cpamp",
            "-v",
            f"{data_vol}:/data:ro",
            image,
            "export-cpa-management-key",
            "--stdout",
        )
        assert stdout_proc.stderr == "", f"unexpected stderr on --stdout: {stdout_proc.stderr!r}"
        assert stdout_proc.stdout == file_key + "\n", "--stdout key did not match --output file byte-for-byte"

        # 5d. Verify /data remained 100% untouched
        after_snap = snapshot_data_volume(image, data_vol)
        assert before_snap == after_snap, f"/data changed during offline export!\nBEFORE:\n{before_snap}\nAFTER:\n{after_snap}"

        print("[6/7] Restarting container and verifying exported key against real built-in CPA v8 Management API ...", flush=True)
        run_cmd("docker", "start", container)
        host_port = run_cmd("docker", "port", container, "18317/tcp").stdout.strip().splitlines()[0].rsplit(":", 1)[1]
        origin = f"http://127.0.0.1:{host_port}"

        wait_for(
            lambda: read_runtime_status(container).get("state") == "ready",
            "embedded CPA ready after restart",
            timeout_s=90,
        )
        health_code, health_body = wait_for(
            lambda: (lambda r: r if r[0] == 200 else None)(http_json(f"{origin}/health")),
            "container /health after restart",
            timeout_s=60,
        )
        assert health_code == 200 and isinstance(health_body, dict) and health_body.get("service") == "cpamp", f"unexpected /health: {health_code} {health_body}"

        good_code, good_body = check_cpa_management_api(container, file_key)
        assert good_code == 200, f"exported key rejected by built-in CPA /v8/management/config: HTTP {good_code}"
        parsed_cfg = json.loads(good_body)
        assert isinstance(parsed_cfg, dict) and "management" in parsed_cfg, "unexpected /v8/management/config payload"

        bad_code, _ = check_cpa_management_api(container, "0" * 64)
        assert bad_code == 401, f"invalid key was not rejected with 401: HTTP {bad_code}"

        print("[7/7] PASS: Docker Full-mode offline export and live CPA v8 authentication verified.", flush=True)
        summary = {
            "result": "PASS",
            "image": image,
            "liveLockRefused": True,
            "offlineOutputMode": "0600",
            "offlineOutputParentMode": "0700",
            "offlineOverwriteRefused": True,
            "offlineStdoutMatchesOutput": True,
            "dataVolumeByteIdentical": True,
            "restartHealthService": health_body.get("service"),
            "cpaV8AuthValidKeyHTTP": good_code,
            "cpaV8AuthWrongKeyHTTP": bad_code,
        }
        print(json.dumps(summary, indent=2), flush=True)
    finally:
        run_cmd("docker", "rm", "-f", container, check=False)
        run_cmd("docker", "volume", "rm", "-f", data_vol, export_vol, check=False)
        if built_image:
            run_cmd("docker", "rmi", "-f", image, check=False)


if __name__ == "__main__":
    main()
