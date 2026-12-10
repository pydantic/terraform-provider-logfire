#!/usr/bin/env python3
# Copyright Pydantic, Inc. 2025, 2026
# SPDX-License-Identifier: MPL-2.0

"""Extract GitHub release notes for a tagged version from CHANGELOG.md."""

from __future__ import annotations

import argparse
import pathlib
import re
import subprocess
import sys

SECTION_RE = re.compile(r"^##\s+(.+?)\s*$")


def parse_changelog_sections(text: str) -> dict[str, str]:
    """Return a mapping of section heading (without leading '## ') to trimmed body."""
    sections: dict[str, list[str]] = {}
    current: str | None = None
    for line in text.splitlines():
        match = SECTION_RE.match(line)
        if match:
            current = match.group(1).strip()
            sections.setdefault(current, [])
            continue
        if current is not None:
            sections[current].append(line)
    return {heading: "\n".join(lines).strip() for heading, lines in sections.items()}


def normalize_version(tag: str) -> str:
    return tag[1:] if tag.startswith("v") else tag


def is_prerelease(tag: str) -> bool:
    return "-" in normalize_version(tag)


def previous_git_tag(tag: str, repo_dir: pathlib.Path) -> str | None:
    """Find the most recent reachable v* tag strictly before `tag`."""
    try:
        out = subprocess.check_output(
            ["git", "-C", str(repo_dir), "tag", "--sort=-v:refname", "--merged", tag, "v*"],
            stderr=subprocess.DEVNULL,
            text=True,
        )
    except (subprocess.CalledProcessError, FileNotFoundError):
        return None
    tags = [line.strip() for line in out.splitlines() if line.strip()]
    want_stable = not is_prerelease(tag)
    seen_target = False
    for candidate in tags:
        if candidate == tag:
            seen_target = True
            continue
        if not seen_target:
            continue
        if want_stable and is_prerelease(candidate):
            continue
        return candidate
    return None


def extract_release_notes(
    changelog_text: str,
    tag: str,
    *,
    repo: str | None = None,
    prev_tag: str | None = None,
) -> str:
    """Extract release notes for `tag` from `changelog_text`."""
    version = normalize_version(tag)
    sections = parse_changelog_sections(changelog_text)

    body = ""
    if is_prerelease(tag):
        base_version = version.split("-", 1)[0]
        for candidate in (version, tag, base_version, "Unreleased"):
            if sections.get(candidate):
                body = sections[candidate]
                break
        if not body:
            body = f"Prerelease `{tag}`."
    else:
        for candidate in (version, tag):
            if candidate in sections:
                body = sections[candidate]
                break
        if not body:
            raise ValueError(
                f"CHANGELOG.md has no non-empty '## {version}' section for stable release tag {tag!r}."
            )

    if repo and prev_tag:
        body = f"{body}\n\n**Full Changelog**: https://github.com/{repo}/compare/{prev_tag}...{tag}"
    return body + "\n"


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True, help="Release tag (e.g. v0.4.0)")
    parser.add_argument("--changelog", default="CHANGELOG.md", help="Path to CHANGELOG.md")
    parser.add_argument(
        "--repo",
        default="pydantic/terraform-provider-logfire",
        help="GitHub owner/repo for Full Changelog compare link (pass empty string to omit)",
    )
    parser.add_argument(
        "--prev-tag",
        default=None,
        help="Previous tag for Full Changelog link (auto-detected from git tags if omitted)",
    )
    parser.add_argument("--output", default=None, help="Output file path (prints to stdout if omitted)")
    args = parser.parse_args(argv)

    changelog_path = pathlib.Path(args.changelog)
    changelog_text = changelog_path.read_text(encoding="utf-8")

    prev_tag = args.prev_tag
    if prev_tag is None and args.repo:
        prev_tag = previous_git_tag(args.tag, changelog_path.resolve().parent)

    try:
        notes = extract_release_notes(
            changelog_text,
            args.tag,
            repo=args.repo or None,
            prev_tag=prev_tag or None,
        )
    except ValueError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1

    if args.output:
        pathlib.Path(args.output).write_text(notes, encoding="utf-8")
    else:
        sys.stdout.write(notes)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
