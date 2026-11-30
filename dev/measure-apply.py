#!/usr/bin/env python3
"""Compare apply and dry-run latency with BEFORE and AFTER Harness binaries."""

import argparse
from collections import Counter
import json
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


def invoke(binary, args, env):
    return subprocess.check_output([binary, *args], env=env)


def check_report(raw, expected, providers, expect_checks):
    report = json.loads(raw)
    checks = report.pop("provider_checks", None)
    if report != expected:
        raise ValueError("shared apply report fields differ")
    if expect_checks and checks is None:
        raise ValueError("candidate preview omitted provider diagnostics")
    if checks is not None:
        expected_names = {"claude", "codex", "kiro"}
        if (
            {row["name"] for row in checks} != expected_names
            or {row["name"] for row in checks if row["approved"]} != set(providers)
            or any(row["result"] != "READY" or row["conflict_count"] for row in checks)
        ):
            raise ValueError("unexpected provider diagnostics")


def measure(binaries, env, samples, root, mode, providers):
    args = ["apply", "--format", "json"]
    if mode == "plan":
        args.append("--dry-run")
    timings = [[] for _ in binaries]
    expected = json.loads(invoke(binaries[0], args, env))
    expected.pop("provider_checks", None)
    for repeat in range(samples + 1):
        order = range(len(binaries)) if repeat % 2 == 0 else reversed(range(len(binaries)))
        for index in order:
            before = time.perf_counter()
            result = invoke(binaries[index], args, env)
            elapsed = (time.perf_counter() - before) * 1000
            check_report(result, expected, providers, mode == "plan" and index == 1)
            if repeat:
                timings[index].append(elapsed)

    for binary, times in zip(binaries, timings):
        print(mode, binary.name, "median/min/max (ms)", *(round(v, 2) for v in
              (statistics.median(times), min(times), max(times))), flush=True)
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
    for name in ("bash", "find", "awk", "jq", "grep", "realpath", "python3"):
        command = shutil.which(name)
        if command is None:
            continue
        wrapper = tools / name
        wrapper.write_text(
            f"#!/bin/sh\nprintf '%s\\n' {name} >> \"$HARNESS_MEASURE_TRACE\"\n"
            f"exec {shlex.quote(command)} \"$@\"\n"
        )
        wrapper.chmod(0o700)
    traced = env | {"PATH": f"{tools}:{env['PATH']}", "HARNESS_MEASURE_TRACE": str(trace)}
    for index, binary in enumerate(binaries):
        trace.write_text("")
        check_report(invoke(binary, args, traced), expected, providers, mode == "plan" and index == 1)
        print(mode, binary.name, "subprocess counts",
              json.dumps(Counter(trace.read_text().splitlines()), sort_keys=True), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binaries", nargs=2, type=Path, metavar="BINARY")
    parser.add_argument("--samples", type=int, default=5)
    parser.add_argument("--providers", type=int, choices=(0, 2), default=2)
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
            "provider/provider-catalog.json", "contract/local-access.json",
        )
        for name in public:
            target = checkout / name
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(repo / name, target)
        for count in dict.fromkeys(args.skills or (8, 86)):
            case = root / str(count)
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
            invoke(binaries[0], ["config", "init", bundle], env)
            invoke(binaries[0], ["apply"], env)
            providers = ("claude", "kiro") if args.providers == 2 else ()
            for name in providers:
                invoke(binaries[0], ["provider", "connect", name], env)
                expected = case / "state" / "runtime" / "skills" / "audit-skill-0"
                link = home / f".{name}" / "skills" / "audit-skill-0"
                if link.readlink() != expected or not (link / "SKILL.md").is_file():
                    raise ValueError(f"fixture provider {name} is not connected")
            print(f"{count} skills, {len(providers)} approved providers", flush=True)
            modes = ("apply", "plan") if args.mode == "both" else (args.mode,)
            for mode in modes:
                measure(binaries, env, args.samples, case, mode, providers)


if __name__ == "__main__":
    main()
