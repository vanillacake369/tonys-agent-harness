#!/usr/bin/env python3
"""변경 전후 Harness 바이너리로 적용과 미리보기 지연 시간을 비교한다."""

import argparse
from collections import Counter
import hashlib
import json
import math
import os
from pathlib import Path
import shlex
import shutil
import statistics
import subprocess
import tempfile
import time


def fixture(root, count):
    root.mkdir(mode=0o700)
    bundle = root / "bundle"
    for kind in ("agent", "dag", "skill", "tool"):
        (bundle / kind).mkdir(parents=True)
    for i in range(count):
        name = f"audit-skill-{i}"
        path = bundle / "skill" / name
        path.mkdir()
        (path / "SKILL.md").write_text(
            f"---\nname: {name}\ndescription: Synthetic measurement.\n---\n\n"
            "Body with a [fixture](NOTES.md).\n\n"
            '```json composition\n{"requires":[],"hints":[]}\n```\n'
        )
        (path / "NOTES.md").write_text("Supporting fixture.\n")
    return bundle


PROVIDERS = ("claude", "codex", "kiro")


def invoke(binary, args, env):
    return subprocess.check_output([binary, *args], env=env, timeout=90)


def file_state(path):
    stat = path.stat()
    return (stat.st_ino, stat.st_mtime_ns, hashlib.sha256(path.read_bytes()).digest())


def fixture_state(env, providers, count):
    state = Path(env["HARNESS_STATE"])
    home = Path(env["HOME"])
    skills = state / "runtime" / "skills"
    active = skills.resolve(strict=True)
    active_link = (skills.lstat().st_ino, skills.readlink())
    ids = {f"audit-skill-{index}" for index in range(count)}
    approvals = sorted(state.glob("provider-*"))
    if {path.name for path in approvals} != {f"provider-{name}" for name in providers}:
        raise ValueError("unexpected Provider approvals")
    links = []
    for name in PROVIDERS:
        directory = home / f".{name}" / "skills"
        if directory.is_symlink() or directory.exists() != (name in providers):
            raise ValueError(f"unexpected skills directory for {name}")
        entries = sorted(directory.iterdir()) if name in providers else []
        if {entry.name for entry in entries} != (ids if name in providers else set()):
            raise ValueError(f"unexpected skill links for {name}")
        for entry in entries:
            target = entry.readlink()
            if target != skills / entry.name or not (entry / "SKILL.md").is_file():
                raise ValueError(f"wrong skill link for {name}")
            links.append((entry.lstat().st_ino, target))
    files = [(path.relative_to(active), file_state(path)) for path in sorted(active.rglob("*")) if path.is_file()]
    return (file_state(Path(env["HARNESS_VAULT"])), (active, active_link), files, [file_state(path) for path in approvals], links)


def prepare(binary, case, checkout, count, providers):
    bundle = fixture(case, count)
    home = case / "home"
    home.mkdir(mode=0o700)
    env = os.environ | {
        "HOME": str(home),
        "HARNESS_REPO": str(checkout),
        "HARNESS_STATE": str(case / "state"),
        "HARNESS_VAULT": str(case / "vault.enc"),
        "HARNESS_AGE_KEY": str(case / "age.key"),
    }
    invoke(binary, ["setup", bundle], env)
    invoke(binary, ["apply"], env)
    for name in providers:
        invoke(binary, ["provider", "connect", name], env)
    return env


def check_report(raw, expected, providers, expect_checks):
    report = json.loads(raw)
    checks = report.pop("provider_checks", None)
    settings = report.pop("provider_settings", None)
    if settings is not None and any(row["result"] != "SKIPPED" for row in settings):
        raise ValueError("unexpected native settings writes in a link-only fixture")
    if report != expected:
        raise ValueError("shared apply report fields differ")
    if expect_checks and checks is None:
        raise ValueError("candidate preview omitted provider diagnostics")
    if checks is not None:
        expected_names = set(PROVIDERS)
        if (
            {row["name"] for row in checks} != expected_names
            or {row["name"] for row in checks if row["approved"]} != set(providers)
            or any(row["result"] != "READY" or row["conflict_count"] for row in checks)
        ):
            raise ValueError("unexpected provider diagnostics")


def measure(binaries, envs, samples, root, mode, providers, count):
    args = ["apply", "--format", "json"]
    if mode == "plan":
        args.append("--dry-run")
    timings = [[] for _ in binaries]
    initial = [fixture_state(env, providers, count) for env in envs]
    expected = None
    for repeat in range(samples + 1):
        order = range(len(binaries)) if repeat % 2 == 0 else reversed(range(len(binaries)))
        for index in order:
            before = time.perf_counter()
            result = invoke(binaries[index], args, envs[index])
            elapsed = (time.perf_counter() - before) * 1000
            if expected is None:
                expected = json.loads(result)
                expected.pop("provider_checks", None)
                expected.pop("provider_settings", None)
            check_report(result, expected, providers, mode == "plan" and index == 1)
            if fixture_state(envs[index], providers, count) != initial[index]:
                raise ValueError(f"{binaries[index].name} changed the active fixture during {mode}")
            if repeat:
                timings[index].append(elapsed)

    for binary, times in zip(binaries, timings):
        p95 = sorted(times)[math.ceil(0.95 * len(times)) - 1]
        print(mode, binary.name, "median/min/max/p95 (ms)",
              *(round(value, 2) for value in (statistics.median(times), min(times), max(times), p95)), flush=True)
    change = statistics.median(timings[1]) / statistics.median(timings[0]) - 1
    if abs(change) < 0.10:
        verdict = "NO_MATERIAL_CHANGE"
    elif max(timings[0]) < min(timings[1]):
        verdict = "REGRESSION"
    elif max(timings[1]) < min(timings[0]):
        verdict = "VERIFIED_IMPROVEMENT"
    else:
        verdict = "UNRESOLVED"
    print(mode, f"median delta {change:+.1%}", verdict, flush=True)

    tools = root / mode / "bin"
    tools.mkdir(parents=True)
    trace = tools.parent / "trace"
    for name in ("bash", "dirname", "find", "awk", "jq", "grep", "realpath", "python3"):
        command = shutil.which(name)
        if command is None:
            continue
        wrapper = tools / name
        wrapper.write_text(
            f"#!/bin/sh\nprintf '%s\\n' {name} >> \"$HARNESS_MEASURE_TRACE\"\n"
            f"exec {shlex.quote(command)} \"$@\"\n"
        )
        wrapper.chmod(0o700)
    for index, (binary, env) in enumerate(zip(binaries, envs)):
        traced = env | {"PATH": f"{tools}:{env['PATH']}", "HARNESS_MEASURE_TRACE": str(trace)}
        trace.write_text("")
        check_report(invoke(binary, args, traced), expected, providers, mode == "plan" and index == 1)
        if fixture_state(env, providers, count) != initial[index]:
            raise ValueError(f"{binary.name} changed the active fixture during tracing")
        print(mode, binary.name, "instrumented subprocess counts",
              json.dumps(Counter(trace.read_text().splitlines()), sort_keys=True), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binaries", nargs=2, type=Path, metavar="BINARY")
    parser.add_argument("--samples", type=int, default=5)
    parser.add_argument("--providers", type=int, choices=(0, 2, 3), default=2)
    parser.add_argument("--mode", choices=("apply", "plan", "both"), default="both")
    parser.add_argument("--skills", type=int, choices=(8, 86), action="append")
    args = parser.parse_args()
    if args.samples < 1:
        parser.error("samples must be positive")
    repo = Path(__file__).resolve().parent.parent
    binaries = [p.resolve(strict=True) for p in args.binaries]
    with tempfile.TemporaryDirectory(prefix="harness-apply-benchmark-") as directory:
        root = Path(directory).resolve()
        checkout = root / "checkout"
        public = (
            "core/environment-public.txt", "core/skill-validate.sh", "core/metadata-validate.py",
            "provider/provider-catalog.json",
        )
        for name in public:
            target = checkout / name
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(repo / name, target)
        # 비교할 이전 바이너리는 체크아웃의 구 계약 경로를 읽는다.
        legacy_contract = checkout / "contract/local-access.json"
        legacy_contract.parent.mkdir()
        shutil.copyfile(repo / "core/tool-access.json", legacy_contract)
        for count in dict.fromkeys(args.skills or (8, 86)):
            case = root / str(count)
            case.mkdir()
            providers = {0: (), 2: ("claude", "kiro"), 3: PROVIDERS}[args.providers]
            envs = [prepare(binaries[0], case / str(index), checkout, count, providers)
                    for index in range(len(binaries))]
            print(f"{count} skills, {len(providers)} approved providers", flush=True)
            modes = ("apply", "plan") if args.mode == "both" else (args.mode,)
            for mode in modes:
                measure(binaries, envs, args.samples, case, mode, providers, count)


if __name__ == "__main__":
    main()
