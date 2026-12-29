#!/usr/bin/env bash
# Copyright Pydantic, Inc. 2025, 2026
# SPDX-License-Identifier: MPL-2.0

set -euo pipefail

# Syncs openapi/api.json and openapi/source.json from a Logfire production release.
#
# Usage:
#   scripts/sync-openapi.sh                                     # Fetch from production Logfire US (/api/openapi.json)
#   scripts/sync-openapi.sh --url <openapi-url>                 # Fetch from a specific public OpenAPI URL
#   scripts/sync-openapi.sh --tag vYYYY-MM-DD.NN                # Fetch from pydantic/platform at a production release tag (requires gh)
#   scripts/sync-openapi.sh --preserve-route-versions <file>    # Preserve earlier first-seen route versions from a pending sync branch

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT_SPEC="$REPO_ROOT/openapi/api.json"
OUT_SOURCE="$REPO_ROOT/openapi/source.json"
OUT_ROUTE_VERSIONS="$REPO_ROOT/internal/client/openapi/route_versions.json"
DEFAULT_URL="https://logfire-us.pydantic.dev/api/openapi.json"
SOURCE_URL=""
PLATFORM_TAG=""
PRESERVE_ROUTE_VERSIONS=""
PLATFORM_SPEC_PATH="src/services/logfire-backend/logfire_backend/tests/openapi/api.json"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --url)
      [[ $# -ge 2 ]] || { echo "--url requires a value" >&2; exit 1; }
      SOURCE_URL="$2"
      shift 2
      ;;
    --tag)
      [[ $# -ge 2 ]] || { echo "--tag requires a value" >&2; exit 1; }
      PLATFORM_TAG="$2"
      shift 2
      ;;
    --preserve-route-versions)
      [[ $# -ge 2 ]] || { echo "--preserve-route-versions requires a value" >&2; exit 1; }
      PRESERVE_ROUTE_VERSIONS="$2"
      shift 2
      ;;
    -h|--help)
      sed -n '6,13p' "$0"
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 1
      ;;
  esac
done

if [[ -n "$SOURCE_URL" && -n "$PLATFORM_TAG" ]]; then
  echo "Pass either --url or --tag, not both." >&2
  exit 1
fi
if [[ -z "$SOURCE_URL" && -z "$PLATFORM_TAG" ]]; then
  SOURCE_URL="$DEFAULT_URL"
fi

RELEASE_TAG_RE='^v[0-9]{4}-[0-9]{2}-[0-9]{2}\.[0-9]+$'
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

RAW_SPEC="$TMP_DIR/raw.json"
HEADERS_FILE="$TMP_DIR/headers.txt"
API_VERSION=""

if [[ -n "$PLATFORM_TAG" ]]; then
  if [[ ! "$PLATFORM_TAG" =~ $RELEASE_TAG_RE ]]; then
    echo "Refusing non-production release tag: $PLATFORM_TAG (expected vYYYY-MM-DD.NN)" >&2
    exit 1
  fi
  command -v gh >/dev/null || { echo "gh CLI is required for --tag" >&2; exit 1; }
  gh api "repos/pydantic/platform/contents/${PLATFORM_SPEC_PATH}?ref=${PLATFORM_TAG}" \
    -H "Accept: application/vnd.github.raw+json" > "$RAW_SPEC"
  RELEASE_TAG="$PLATFORM_TAG"
  SOURCE_LABEL="github://pydantic/platform/${PLATFORM_SPEC_PATH}@${PLATFORM_TAG}"
else
  curl -fsSL --connect-timeout 15 --max-time 60 --retry 3 --retry-delay 2 \
    -D "$HEADERS_FILE" -o "$RAW_SPEC" "$SOURCE_URL"
  # Keep the last matching header across any redirect hops, and handle optional whitespace or colons in values.
  RELEASE_TAG="$(awk 'tolower($0) ~ /^logfire-version:[[:space:]]*/ { sub(/^[^:]+:[[:space:]]*/, ""); gsub("\r", ""); v=$0 } END { print v }' "$HEADERS_FILE")"
  API_VERSION="$(awk 'tolower($0) ~ /^x-api-version:[[:space:]]*/ { sub(/^[^:]+:[[:space:]]*/, ""); gsub("\r", ""); v=$0 } END { print v }' "$HEADERS_FILE")"
  if [[ ! "$RELEASE_TAG" =~ $RELEASE_TAG_RE ]]; then
    echo "Refusing OpenAPI sync: Logfire-Version header '$RELEASE_TAG' is not a production release tag (expected vYYYY-MM-DD.NN)" >&2
    exit 1
  fi
  SOURCE_LABEL="$SOURCE_URL"
fi

mkdir -p "$REPO_ROOT/openapi"
python3 - "$RAW_SPEC" "$OUT_SPEC" "$OUT_SOURCE" "$OUT_ROUTE_VERSIONS" "$SOURCE_LABEL" "$RELEASE_TAG" "$API_VERSION" "$PRESERVE_ROUTE_VERSIONS" <<'PY'
import json
import os
import re
import sys

(
    raw_path,
    out_spec,
    out_source,
    out_route_versions,
    source_label,
    release_tag,
    api_version,
    preserve_route_versions,
) = sys.argv[1:9]
with open(raw_path, "r", encoding="utf-8") as f:
    spec = json.load(f)

if not isinstance(spec, dict) or not spec.get("openapi") or not spec.get("paths"):
    raise SystemExit("Downloaded file does not look like a valid OpenAPI specification")

prev_spec_paths = {}
if os.path.exists(out_spec):
    with open(out_spec, "r", encoding="utf-8") as f:
        prev_spec_paths = json.load(f).get("paths", {})

with open(out_spec, "w", encoding="utf-8") as f:
    json.dump(spec, f, indent=2, ensure_ascii=False)
    f.write("\n")

meta = {
    "source_url": source_label,
    "release_tag": release_tag,
}
if api_version:
    meta["api_version"] = api_version

with open(out_source, "w", encoding="utf-8") as f:
    json.dump(meta, f, indent=2, ensure_ascii=False)
    f.write("\n")

# Record the first-seen release_tag for newly added non-deprecated, non-preview
# collection/singleton /vN/* routes in route_versions.json so missing-route 404s
# on older self-hosted deployments automatically surface an accurate upgrade floor.
# Preview routes require an opt-in header and are not supported by the provider, so
# they are skipped here and stamped only when they leave preview. Only runs when a
# prior openapi/api.json exists so bootstrapping never stamps historical routes.
if prev_spec_paths and os.path.exists(out_route_versions):
    with open(out_route_versions, "r", encoding="utf-8") as f:
        route_versions = json.load(f)
    pending_route_versions = {}
    if preserve_route_versions:
        with open(preserve_route_versions, "r", encoding="utf-8") as f:
            loaded = json.load(f)
            if isinstance(loaded, dict):
                pending_route_versions = loaded

    def parse_release_tag(tag):
        m = re.match(r"^v(\d{4}-\d{2}-\d{2})\.(\d+)$", tag or "")
        return (m.group(1), int(m.group(2))) if m else None

    current_parsed = parse_release_tag(release_tag)
    versioned_re = re.compile(r"^/v[0-9]+/")
    item_param_re = re.compile(r"/\{[^/]+\}/?$")
    changed = False
    for path, methods in spec.get("paths", {}).items():
        if not versioned_re.match(path) or item_param_re.search(path):
            continue
        prev_methods_lower = {
            k.lower()
            for k, prev_op in prev_spec_paths.get(path, {}).items()
            if isinstance(prev_op, dict)
            and not prev_op.get("deprecated")
            and prev_op.get("x-stability") != "preview"
        }
        for method, op in methods.items():
            m_lower = method.lower()
            m = method.upper()
            if m not in {"GET", "POST", "PUT", "PATCH", "DELETE"}:
                continue
            if not isinstance(op, dict) or op.get("deprecated") or op.get("x-stability") == "preview":
                continue
            key = f"{m} /api{path}"
            if key not in route_versions and m_lower not in prev_methods_lower:
                pending_entry = pending_route_versions.get(key)
                pending_min = (
                    pending_entry.get("minimum_release")
                    if isinstance(pending_entry, dict)
                    else None
                )
                pending_parsed = parse_release_tag(pending_min) if isinstance(pending_min, str) else None
                if (
                    isinstance(pending_entry, dict)
                    and isinstance(pending_min, str)
                    and pending_min
                    and (
                        pending_parsed is None
                        or current_parsed is None
                        or pending_parsed <= current_parsed
                    )
                ):
                    route_versions[key] = pending_entry
                else:
                    route_versions[key] = {"minimum_release": release_tag}
                changed = True
    if changed:
        sorted_versions = dict(
            sorted(route_versions.items(), key=lambda kv: (kv[0].split(" ", 1)[1], kv[0].split(" ", 1)[0]))
        )
        with open(out_route_versions, "w", encoding="utf-8") as f:
            json.dump(sorted_versions, f, indent=2, ensure_ascii=False)
            f.write("\n")
PY

echo "Synced openapi/api.json for Logfire release $RELEASE_TAG"
