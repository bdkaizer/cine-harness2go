#!/usr/bin/env python3
"""Structural lint over spec/quint/*.qnt enforcing RefinementIgnoresScores.

Verifies that no refinement, recursion, stage, or schedule module references
`judgedScoreTaint`, `judgedGen`, or `rawDatasetHasRubric` (which exist solely in
`answer_free.qnt` for the post-hoc judge transition).
"""

from __future__ import annotations

from pathlib import Path
import sys

QUINT_DIR = Path(__file__).resolve().parent
FORBIDDEN_IN_REFINEMENT = ("judgedScoreTaint", "judgedGen", "rawDatasetHasRubric")
REFINEMENT_MODULES = (
    "types.qnt",
    "ledger.qnt",
    "stage.qnt",
    "recursion_agg.qnt",
    "recursion_seq.qnt",
    "runmark.qnt",
    "schedule.qnt",
    "broker.qnt",
)


def main() -> int:
    errors: list[str] = []
    for name in REFINEMENT_MODULES:
        src = (QUINT_DIR / name).read_text(encoding="utf-8")
        for token in FORBIDDEN_IN_REFINEMENT:
            if token in src:
                errors.append(f"{name} references forbidden grader symbol {token!r}")

    af_src = (QUINT_DIR / "answer_free.qnt").read_text(encoding="utf-8")
    # Ensure buildRefinementEvidence and buildSelectionEvidence never read judgedScoreTaint/rawDatasetHasRubric.
    for fn_name in ("buildRefinementEvidence", "buildSelectionEvidence", "runReflectionTaint"):
        start = af_src.index(f"pure def {fn_name}")
        end = af_src.index("\n\n", start)
        body = af_src[start:end]
        for token in FORBIDDEN_IN_REFINEMENT:
            if f"ts.{token}" in body:
                errors.append(f"answer_free.qnt:{fn_name} reads ts.{token}")

    if errors:
        for e in errors:
            print(f"FAIL: {e}", file=sys.stderr)
        return 1
    print(f"OK: verified {len(REFINEMENT_MODULES)} Quint refinement modules + answer_free transitions are score-free.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
