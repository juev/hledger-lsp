"""Check and summarize a complete, uncached Go JSON regression transcript."""

import json
import sys
from collections import Counter
from pathlib import Path


def summarize(packages, transcript):
    starts = Counter()
    ends = Counter()
    package_ends = {}
    skips = set()
    counts = Counter()
    with transcript.open(encoding="utf-8") as stream:
        for line in stream:
            event = json.loads(line)
            action = event["Action"]
            package = event.get("Package")
            case = event.get("Test")
            if not case:
                if action in {"pass", "fail", "skip"}:
                    assert package not in package_ends, package
                    package_ends[package] = action
                continue
            key = (package, case)
            if action == "run":
                starts[key] += 1
            elif action in {"pass", "fail", "skip"}:
                ends[key] += 1
                counts[action, "subtest" if "/" in case else "root"] += 1
                if action == "skip":
                    skips.add(key)
    assert package_ends.keys() == packages, (packages - package_ends.keys(), package_ends.keys() - packages)
    assert starts and starts == ends, (starts - ends, ends - starts)
    return package_ends, counts, sorted(f"{package}:{case}" for package, case in skips)


if __name__ == "__main__":
    if len(sys.argv) < 3:
        sys.exit("usage: hledger-regression-summary.py PACKAGES TRANSCRIPT [TRANSCRIPT ...]")
    packages = set(Path(sys.argv[1]).read_text(encoding="utf-8").splitlines())
    failed = False
    for name in sys.argv[2:]:
        package_ends, counts, skips = summarize(packages, Path(name))
        print(json.dumps({
            "transcript": Path(name).name,
            "packages": Counter(package_ends.values()),
            "tests": {f"{action}_{level}": count for (action, level), count in sorted(counts.items())},
            "skips": skips,
        }, indent=2))
        failed |= "fail" in package_ends.values() or any(action == "fail" for action, _ in counts)
    sys.exit(int(failed))
