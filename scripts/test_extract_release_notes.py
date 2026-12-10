# Copyright Pydantic, Inc. 2025, 2026
# SPDX-License-Identifier: MPL-2.0

"""Unit tests for scripts/extract-release-notes.py."""

from __future__ import annotations

import importlib.util
import pathlib
import unittest

SCRIPT_PATH = pathlib.Path(__file__).resolve().parent / "extract-release-notes.py"
SPEC = importlib.util.spec_from_file_location("extract_release_notes", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
MOD = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(MOD)

SAMPLE_CHANGELOG = """\
## Unreleased

ENHANCEMENTS:
- Pending item.

## 0.4.0

BREAKING CHANGES:
- Removed old field.

FEATURES:
- Added new feature.

## 0.3.5

FEATURES:
- Added user agent option.
"""


class ExtractReleaseNotesTests(unittest.TestCase):
    def test_extracts_stable_section_with_compare_link(self) -> None:
        out = MOD.extract_release_notes(
            SAMPLE_CHANGELOG,
            "v0.4.0",
            repo="pydantic/terraform-provider-logfire",
            prev_tag="v0.3.5",
        )
        self.assertIn("BREAKING CHANGES:\n- Removed old field.", out)
        self.assertIn("FEATURES:\n- Added new feature.", out)
        self.assertNotIn("Pending item.", out)
        self.assertNotIn("Added user agent option.", out)
        self.assertTrue(
            out.endswith(
                "**Full Changelog**: https://github.com/pydantic/terraform-provider-logfire/compare/v0.3.5...v0.4.0\n"
            )
        )

    def test_fails_when_stable_section_missing_or_empty(self) -> None:
        with self.assertRaises(ValueError):
            MOD.extract_release_notes(SAMPLE_CHANGELOG, "v0.4.1")
        with self.assertRaises(ValueError):
            MOD.extract_release_notes("## 0.4.1\n\n## 0.4.0\n- x\n", "v0.4.1")

    def test_prerelease_falls_back_to_unreleased(self) -> None:
        out = MOD.extract_release_notes(
            SAMPLE_CHANGELOG,
            "v0.4.1-rc.1",
            repo="pydantic/terraform-provider-logfire",
            prev_tag="v0.4.0",
        )
        self.assertIn("Pending item.", out)
        self.assertIn("compare/v0.4.0...v0.4.1-rc.1", out)

    def test_prerelease_without_unreleased_returns_minimal_note(self) -> None:
        out = MOD.extract_release_notes("## 0.4.0\n- x\n", "v0.4.1-rc.1")
        self.assertEqual(out, "Prerelease `v0.4.1-rc.1`.\n")


if __name__ == "__main__":
    unittest.main()
