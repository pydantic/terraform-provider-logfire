#!/usr/bin/env python3
# Copyright Pydantic, Inc. 2025, 2026
# SPDX-License-Identifier: MPL-2.0
"""Generate a deterministic OpenAPI contract brief for authoring a Terraform resource."""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path
from typing import Any

HTTP_METHODS = ("get", "post", "put", "patch", "delete")


def _load_json(path: Path) -> dict[str, Any]:
    if not path.exists():
        return {}
    data = json.loads(path.read_text(encoding="utf-8"))
    return data if isinstance(data, dict) else {}


def _extract_operations(spec: dict[str, Any]) -> list[dict[str, Any]]:
    ops: list[dict[str, Any]] = []
    paths = spec.get("paths")
    if not isinstance(paths, dict):
        return ops
    for path, item in sorted(paths.items()):
        if not isinstance(item, dict):
            continue
        for method in HTTP_METHODS:
            op = item.get(method)
            if isinstance(op, dict):
                ops.append(
                    {
                        "method": method.upper(),
                        "path": path,
                        "key": f"{method.upper()} {path}",
                        "operation": op,
                    }
                )
    return ops


def _collect_refs(node: Any, refs: set[str]) -> None:
    if isinstance(node, dict):
        ref = node.get("$ref")
        if isinstance(ref, str) and ref.startswith("#/components/schemas/"):
            refs.add(ref.removeprefix("#/components/schemas/"))
        for val in node.values():
            _collect_refs(val, refs)
    elif isinstance(node, list):
        for item in node:
            _collect_refs(item, refs)


def _expand_schemas(spec: dict[str, Any], seed_refs: set[str]) -> dict[str, Any]:
    all_schemas = spec.get("components", {}).get("schemas", {})
    if not isinstance(all_schemas, dict):
        return {}
    resolved: dict[str, Any] = {}
    queue = sorted(seed_refs)
    while queue:
        name = queue.pop(0)
        if name in resolved or name not in all_schemas:
            continue
        schema = all_schemas[name]
        resolved[name] = schema
        nested: set[str] = set()
        _collect_refs(schema, nested)
        for dep in sorted(nested):
            if dep not in resolved:
                queue.append(dep)
    return resolved


def _find_go_methods(client_gen: Path, operation_ids: set[str]) -> dict[str, str]:
    """Map OpenAPI operationId -> generated Go method prefix on *openapi.Client."""
    if not client_gen.exists() or not operation_ids:
        return {}
    text = client_gen.read_text(encoding="utf-8")
    # oapi-codegen emits New<CamelOp>Request / New<CamelOp>RequestWithBody functions.
    funcs = set(re.findall(r"^func New([A-Za-z0-9_]+)Request(?:WithBody)?\(", text, flags=re.MULTILINE))
    mapping: dict[str, str] = {}
    for op_id in sorted(operation_ids):
        camel = "".join(part[:1].upper() + part[1:] for part in re.split(r"[^A-Za-z0-9]+", op_id) if part)
        if camel in funcs:
            mapping[op_id] = camel
    return mapping


def list_not_yet_implemented(coverage: dict[str, Any], spec: dict[str, Any]) -> str:
    ignored = coverage.get("ignored", {})
    if not isinstance(ignored, dict):
        ignored = {}
    ops_by_key = {o["key"]: o["operation"] for o in _extract_operations(spec)}
    pending = [
        (key, entry)
        for key, entry in sorted(ignored.items())
        if isinstance(entry, dict) and entry.get("category") == "not_yet_implemented"
    ]
    if not pending:
        return "No `not_yet_implemented` routes remain in `openapi/coverage.json`."
    lines = ["## Unimplemented Routes (`not_yet_implemented`)", ""]
    for key, entry in pending:
        op = ops_by_key.get(key, {})
        stability = op.get("x-stability", "ga")
        reason = entry.get("reason", "")
        lines.append(f"- `{key}` (`{stability}`) — {reason}")
    return "\n".join(lines)


def build_brief(
    *,
    spec: dict[str, Any],
    coverage: dict[str, Any],
    route_versions: dict[str, Any],
    client_gen: Path,
    path_prefix: str,
    resource_name: str = "",
) -> str:
    prefix = path_prefix.strip()
    if not prefix.startswith("/"):
        prefix = "/" + prefix
    if prefix.startswith("/api/"):
        prefix = prefix[len("/api") :]

    matched = [
        entry
        for entry in _extract_operations(spec)
        if entry["path"].startswith(prefix) or prefix in entry["path"]
    ]
    if not matched:
        raise ValueError(f"No OpenAPI operations matched path filter {path_prefix!r}")

    ignored = coverage.get("ignored", {})
    if not isinstance(ignored, dict):
        ignored = {}

    op_ids = {
        str(entry["operation"]["operationId"])
        for entry in matched
        if isinstance(entry["operation"].get("operationId"), str)
    }
    go_methods = _find_go_methods(client_gen, op_ids)

    seed_refs: set[str] = set()
    min_releases: set[str] = set()
    stabilities: set[str] = set()

    title = f"# OpenAPI Resource Authoring Brief: `{resource_name or prefix}`"
    lines: list[str] = [title, ""]
    lines.append(f"- **Path filter:** `{prefix}`")
    lines.append(f"- **Matched operations:** {len(matched)}")
    lines.append("")
    lines.append("## Operations")
    lines.append("")

    for entry in matched:
        key = entry["key"]
        method = entry["method"]
        path = entry["path"]
        op = entry["operation"]
        op_id = str(op.get("operationId", ""))
        stability = str(op.get("x-stability", "ga"))
        stabilities.add(stability)
        deprecated = bool(op.get("deprecated", False))
        summary = str(op.get("summary", "")).strip()
        rv_key = f"{method} /api{path}" if not path.startswith("/api/") else key
        min_rel = ""
        rv_entry = route_versions.get(rv_key) or route_versions.get(key)
        if isinstance(rv_entry, dict) and isinstance(rv_entry.get("minimum_release"), str):
            min_rel = rv_entry["minimum_release"]
            min_releases.add(min_rel)

        cov_entry = ignored.get(key)
        if isinstance(cov_entry, dict):
            cov_status = f"ignored (`{cov_entry.get('category', 'unknown')}`)"
        elif stability == "preview":
            cov_status = "preview (skipped / unsupported by provider)"
        else:
            cov_status = "active / uncovered"

        lines.append(f"### `{key}`")
        if summary:
            lines.append(f"- **Summary:** {summary}")
        lines.append(f"- **Stability:** `{stability}`" + (" (DEPRECATED)" if deprecated else ""))
        lines.append(f"- **Coverage manifest:** {cov_status}")
        if min_rel:
            lines.append(f"- **Minimum self-hosted release:** `{min_rel}`")
        if op_id:
            go_name = go_methods.get(op_id)
            if go_name:
                lines.append(f"- **Generated Go client method:** `r.client.OpenAPI().{go_name}(...)` (`operationId`: `{op_id}`)")
            else:
                lines.append(f"- **operationId:** `{op_id}`")

        params = op.get("parameters")
        if isinstance(params, list) and params:
            param_bits = []
            for p in params:
                if isinstance(p, dict):
                    req = "required" if p.get("required") else "optional"
                    param_bits.append(f"`{p.get('name')}` ({p.get('in')}, {req})")
            if param_bits:
                lines.append(f"- **Parameters:** {', '.join(param_bits)}")

        req_body = op.get("requestBody")
        if isinstance(req_body, dict):
            _collect_refs(req_body, seed_refs)
            content = req_body.get("content", {})
            if isinstance(content, dict) and "application/json" in content:
                schema = content["application/json"].get("schema", {})
                lines.append(f"- **Request body (`application/json`):** `{json.dumps(schema, sort_keys=True)}`")

        responses = op.get("responses")
        if isinstance(responses, dict):
            resp_bits = []
            for code, r_obj in sorted(responses.items()):
                if not isinstance(r_obj, dict):
                    continue
                if code.startswith("2"):
                    _collect_refs(r_obj, seed_refs)
                content = r_obj.get("content", {})
                if isinstance(content, dict) and "application/json" in content:
                    schema = content["application/json"].get("schema", {})
                    resp_bits.append(f"`{code}`: `{json.dumps(schema, sort_keys=True)}`")
                else:
                    resp_bits.append(f"`{code}`: (no JSON body)")
            if resp_bits:
                lines.append(f"- **Responses:** {'; '.join(resp_bits)}")
        lines.append("")

    schemas = _expand_schemas(spec, seed_refs)
    if schemas:
        lines.append("## Referenced Component Schemas")
        lines.append("")
        for name in sorted(schemas):
            lines.append(f"### `{name}`")
            lines.append("```json")
            lines.append(json.dumps(schemas[name], indent=2, sort_keys=True))
            lines.append("```")
            lines.append("")

    lines.append("## Authoring Checklist")
    lines.append("")
    if "preview" in stabilities:
        lines.append("- **Do not implement `preview` routes yet:** routes with `x-stability: preview` are skipped by `TestOpenAPIRouteCoverage` and forbidden in production provider code until they leave preview.")
    non_ga_supported = sorted(s for s in stabilities if s not in {"ga", "preview"})
    if non_ga_supported:
        lines.append(f"- Note non-GA stability (`{', '.join(non_ga_supported)}`) clearly in resource description and `CHANGELOG.md`.")
    if min_releases:
        lines.append(f"- Minimum self-hosted release from `route_versions.json`: `{', '.join(sorted(min_releases))}`.")
    lines.append("- Follow `.agents/skills/author-terraform-resource/SKILL.md` and `CONTRIBUTING.md`.")
    lines.append("- Remove covered routes from `openapi/coverage.json` (if currently listed as `not_yet_implemented`).")
    lines.append("- Run `make generate && make fmt && make lint && make test` before opening/updating the PR.")
    return "\n".join(lines).rstrip() + "\n"


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--openapi", default="openapi/api.json", help="Path to openapi/api.json")
    parser.add_argument("--coverage", default="openapi/coverage.json", help="Path to openapi/coverage.json")
    parser.add_argument(
        "--route-versions",
        default="internal/client/openapi/route_versions.json",
        help="Path to route_versions.json",
    )
    parser.add_argument(
        "--client-gen",
        default="internal/client/openapi/client.gen.go",
        help="Path to generated oapi-codegen Go client",
    )
    parser.add_argument("--list-unimplemented", action="store_true", help="List all not_yet_implemented routes")
    parser.add_argument("--path-prefix", default="", help="OpenAPI path prefix/filter (e.g. /v1/projects/{project_id}/variables/)")
    parser.add_argument("--resource-name", default="", help="Target Terraform resource name (e.g. logfire_project_variable)")
    parser.add_argument("--output", default="", help="Optional output file path (defaults to stdout)")
    args = parser.parse_args(argv)

    spec = _load_json(Path(args.openapi))
    coverage = _load_json(Path(args.coverage))
    route_versions = _load_json(Path(args.route_versions))

    if args.list_unimplemented:
        text = list_not_yet_implemented(coverage, spec) + "\n"
    elif args.path_prefix:
        try:
            text = build_brief(
                spec=spec,
                coverage=coverage,
                route_versions=route_versions,
                client_gen=Path(args.client_gen),
                path_prefix=args.path_prefix,
                resource_name=args.resource_name,
            )
        except ValueError as err:
            print(f"error: {err}", file=sys.stderr)
            return 1
    else:
        parser.error("specify either --list-unimplemented or --path-prefix")

    if args.output:
        Path(args.output).write_text(text, encoding="utf-8")
    else:
        sys.stdout.write(text)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
