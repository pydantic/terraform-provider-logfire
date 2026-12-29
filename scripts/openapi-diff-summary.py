#!/usr/bin/env python3
# Copyright Pydantic, Inc. 2025, 2026
# SPDX-License-Identifier: MPL-2.0
"""Produce a compact, deterministic Markdown summary of OpenAPI 3.x spec changes."""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from typing import Any

HTTP_METHODS = ("get", "post", "put", "patch", "delete", "head", "options", "trace")
MAX_ITEMS_PER_SECTION = 30


def _load_json(path: str | None) -> dict[str, Any]:
    if not path:
        return {}
    p = Path(path)
    if not p.exists():
        return {}
    data = json.loads(p.read_text(encoding="utf-8"))
    return data if isinstance(data, dict) else {}


def _extract_operations(spec: dict[str, Any]) -> dict[tuple[str, str], dict[str, Any]]:
    ops: dict[tuple[str, str], dict[str, Any]] = {}
    paths = spec.get("paths")
    if not isinstance(paths, dict):
        return ops
    for path, item in paths.items():
        if not isinstance(item, dict):
            continue
        for method in HTTP_METHODS:
            op = item.get(method)
            if isinstance(op, dict):
                ops[(path, method.upper())] = op
    return ops


def _stability(op: dict[str, Any]) -> str:
    raw = op.get("x-stability")
    return str(raw) if raw else "ga"


def _changed_op_parts(old_op: dict[str, Any], new_op: dict[str, Any]) -> list[str]:
    parts: list[str] = []
    for key in ("parameters", "requestBody", "responses", "security"):
        if old_op.get(key) != new_op.get(key):
            parts.append(key)
    if not parts and old_op != new_op:
        parts.append("metadata")
    return parts


def _format_list(items: list[str], limit: int = MAX_ITEMS_PER_SECTION) -> list[str]:
    lines = [f"- {item}" for item in items[:limit]]
    if len(items) > limit:
        lines.append(f"- … and {len(items) - limit} more")
    return lines


def summarize(
    base_spec: dict[str, Any],
    head_spec: dict[str, Any],
    *,
    base_tag: str = "",
    head_tag: str = "",
    base_route_versions: dict[str, Any] | None = None,
    head_route_versions: dict[str, Any] | None = None,
) -> str:
    base_ops = _extract_operations(base_spec)
    head_ops = _extract_operations(head_spec)

    added_ga: list[str] = []
    added_beta: list[str] = []
    added_preview: list[str] = []
    removed: list[str] = []
    promoted_ga: list[str] = []
    stability_changed: list[str] = []
    newly_deprecated: list[str] = []
    modified_ops: list[str] = []

    for key in sorted(head_ops.keys() - base_ops.keys()):
        path, method = key
        op = head_ops[key]
        stab = _stability(op)
        entry = f"`{method} {path}`"
        if stab == "ga":
            added_ga.append(entry)
        elif stab == "preview":
            added_preview.append(f"{entry} (`{stab}`)")
        else:
            added_beta.append(f"{entry} (`{stab}`)")

    for key in sorted(base_ops.keys() - head_ops.keys()):
        path, method = key
        removed.append(f"`{method} {path}`")

    for key in sorted(base_ops.keys() & head_ops.keys()):
        path, method = key
        old_op = base_ops[key]
        new_op = head_ops[key]
        if old_op == new_op:
            continue
        old_stab = _stability(old_op)
        new_stab = _stability(new_op)
        if old_stab != "ga" and new_stab == "ga":
            promoted_ga.append(f"`{method} {path}` (`{old_stab}` → `ga`)")
        elif old_stab != new_stab:
            stability_changed.append(f"`{method} {path}` (`{old_stab}` → `{new_stab}`)")
        if not old_op.get("deprecated") and new_op.get("deprecated"):
            newly_deprecated.append(f"`{method} {path}`")
        parts = _changed_op_parts(old_op, new_op)
        if parts and parts != ["metadata"]:
            modified_ops.append(f"`{method} {path}` ({', '.join(parts)})")

    base_schemas = base_spec.get("components", {}).get("schemas", {})
    head_schemas = head_spec.get("components", {}).get("schemas", {})
    if not isinstance(base_schemas, dict):
        base_schemas = {}
    if not isinstance(head_schemas, dict):
        head_schemas = {}

    added_schemas = [f"`{name}`" for name in sorted(head_schemas.keys() - base_schemas.keys())]
    removed_schemas = [f"`{name}`" for name in sorted(base_schemas.keys() - head_schemas.keys())]
    modified_schemas = [
        f"`{name}`"
        for name in sorted(base_schemas.keys() & head_schemas.keys())
        if base_schemas[name] != head_schemas[name]
    ]

    base_sec = base_spec.get("components", {}).get("securitySchemes", {})
    head_sec = head_spec.get("components", {}).get("securitySchemes", {})
    if not isinstance(base_sec, dict):
        base_sec = {}
    if not isinstance(head_sec, dict):
        head_sec = {}

    added_sec = [f"`{name}`" for name in sorted(head_sec.keys() - base_sec.keys())]
    removed_sec = [f"`{name}`" for name in sorted(base_sec.keys() - head_sec.keys())]
    modified_sec = [
        f"`{name}`"
        for name in sorted(base_sec.keys() & head_sec.keys())
        if base_sec[name] != head_sec[name]
    ]

    new_route_floors: list[str] = []
    if base_route_versions is not None and head_route_versions is not None:
        for route in sorted(head_route_versions.keys() - base_route_versions.keys()):
            entry = head_route_versions[route]
            min_rel = entry.get("minimum_release", "") if isinstance(entry, dict) else ""
            if min_rel:
                new_route_floors.append(f"`{route}` (min `{min_rel}`)")
            else:
                new_route_floors.append(f"`{route}`")

    heading = "### OpenAPI Changes"
    if base_tag and head_tag and base_tag != head_tag:
        heading = f"### OpenAPI Changes (`{base_tag}` → `{head_tag}`)"
    elif head_tag:
        heading = f"### OpenAPI Changes (`{head_tag}`)"

    sections: list[str] = [heading]
    has_details = False

    def _add_section(title: str, items: list[str]) -> None:
        nonlocal has_details
        if not items:
            return
        has_details = True
        sections.append(f"\n**{title} ({len(items)}):**")
        sections.extend(_format_list(items))

    _add_section("Added GA endpoints", added_ga)
    _add_section("Promoted to GA", promoted_ga)
    _add_section("Stability changes", stability_changed)
    _add_section("Added beta endpoints", added_beta)
    _add_section("Added preview endpoints", added_preview)
    _add_section("Removed endpoints", removed)
    _add_section("Newly deprecated endpoints", newly_deprecated)
    _add_section("Modified endpoints", modified_ops)
    _add_section("Added schemas", added_schemas)
    _add_section("Removed schemas", removed_schemas)
    _add_section("Modified schemas", modified_schemas)
    _add_section("Added security schemes", added_sec)
    _add_section("Removed security schemes", removed_sec)
    _add_section("Modified security schemes", modified_sec)
    _add_section("New `route_versions.json` entries", new_route_floors)

    if not has_details:
        sections.append("\n- Unclassified OpenAPI changes (no endpoint, schema, or security-scheme changes detected).")

    return "\n".join(sections) + "\n"


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, help="Path to baseline OpenAPI JSON (e.g. origin/main)")
    parser.add_argument("--head", required=True, help="Path to updated OpenAPI JSON")
    parser.add_argument("--base-tag", default="", help="Baseline Logfire release tag")
    parser.add_argument("--head-tag", default="", help="Updated Logfire release tag")
    parser.add_argument("--base-route-versions", default="", help="Optional baseline route_versions.json")
    parser.add_argument("--head-route-versions", default="", help="Optional updated route_versions.json")
    args = parser.parse_args(argv)

    base_rv = _load_json(args.base_route_versions) if args.base_route_versions else None
    head_rv = _load_json(args.head_route_versions) if args.head_route_versions else None
    sys.stdout.write(
        summarize(
            _load_json(args.base),
            _load_json(args.head),
            base_tag=args.base_tag,
            head_tag=args.head_tag,
            base_route_versions=base_rv,
            head_route_versions=head_rv,
        )
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
