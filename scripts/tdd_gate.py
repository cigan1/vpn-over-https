#!/usr/bin/env python3
"""Blocking CI gate for the TDD artifact.

`go test ./...` proves the tests pass. It does not prove the tests still
correspond to the specification: a scenario can be marked green while its
`test_ref` points at a function that was deleted or renamed, and nothing
notices. This gate closes that gap.

It checks:

1. The artifact is structurally valid.
2. Every scenario marked green has a `test_ref` whose file exists and whose
   test name actually appears in that file.
3. It reports, without gating, how many scenarios are implemented. Gating on
   the unimplemented remainder would block every future change until the whole
   v1 plan is built, which is not what a regression gate is for.

Exit code 1 means the artifact and the test suite have drifted.
"""

from __future__ import annotations

import pathlib
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
ARTIFACT = ROOT / "tdd" / "vpn-over-https.tdd.yaml"
VALIDATOR = pathlib.Path.home() / ".claude/skills/prd-to-tdd/scripts/tdd_artifact.py"


def load_artifact():
    try:
        import yaml
    except ImportError:
        sys.exit("gate: pyyaml is required (pip install pyyaml)")
    if not ARTIFACT.exists():
        sys.exit(f"gate: {ARTIFACT} is missing")
    return yaml.safe_load(ARTIFACT.read_text())


def validate_structure() -> None:
    if not VALIDATOR.exists():
        print("gate: canonical validator not installed here; skipping structural check")
        return
    result = subprocess.run(
        [sys.executable, str(VALIDATOR), "validate", str(ARTIFACT)],
        capture_output=True,
        text=True,
    )
    # The validator prints a warning per scenario lacking a mutation run or a
    # test ref. Those are tracked debt, not gate failures, and would bury the
    # one line that matters.
    for line in (result.stdout or result.stderr).splitlines():
        if line.startswith("warning:"):
            continue
        if line.strip():
            print(line.strip())
    if result.returncode != 0:
        sys.exit("gate: the artifact is structurally invalid")


def check_green_scenarios(data) -> tuple[int, int, int]:
    errors: list[str] = []
    green = red = total = 0

    for req in data.get("requirements", []):
        for sc in req.get("scenarios", []):
            total += 1
            if sc.get("status") != "green":
                red += 1
                continue
            green += 1

            ref = sc.get("test_ref")
            if not ref:
                errors.append(f'{sc["id"]}: marked green with no test_ref')
                continue

            path, _, name = ref.partition("::")
            target = ROOT / path
            if not target.exists():
                errors.append(f'{sc["id"]}: {path} does not exist')
                continue
            if name and name not in target.read_text():
                errors.append(f'{sc["id"]}: {name} is not in {path}')

    for err in errors:
        print(f"gate: {err}", file=sys.stderr)
    if errors:
        sys.exit(f"gate: {len(errors)} scenario reference(s) drifted")
    return total, green, red


def main() -> None:
    validate_structure()
    data = load_artifact()
    total, green, red = check_green_scenarios(data)

    implemented = round(100 * green / total) if total else 0
    print(f"gate: {green}/{total} scenarios implemented ({implemented}%), {red} not yet built")
    print("gate: every green scenario resolves to a test that exists")
    print()
    print("note: the unimplemented scenarios are tracked work, not passing checks.")
    print("      See the PR body and tdd/vpn-over-https.tdd.yaml for the remainder.")


if __name__ == "__main__":
    main()
