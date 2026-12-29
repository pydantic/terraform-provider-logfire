#!/usr/bin/env python3
# Copyright Pydantic, Inc. 2025, 2026
# SPDX-License-Identifier: MPL-2.0
"""Unit tests for the route_versions.json sync logic in scripts/sync-openapi.sh."""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

_SCRIPT_PATH = Path(__file__).with_name("sync-openapi.sh")


def _extract_sync_python() -> str:
    text = _SCRIPT_PATH.read_text(encoding="utf-8")
    return text.split("<<'PY'\n", 1)[1].rsplit("\nPY\n", 1)[0]


_SYNC_PYTHON = _extract_sync_python()


def _run_sync_step(
    td: Path,
    raw_spec: dict[str, object],
    release_tag: str,
    preserve_route_versions: Path | None = None,
) -> dict[str, dict[str, str]]:
    raw_path = td / f"raw-{release_tag}.json"
    raw_path.write_text(json.dumps(raw_spec), encoding="utf-8")
    out_spec = td / "api.json"
    out_source = td / "source.json"
    out_rv = td / "route_versions.json"
    subprocess.run(
        [
            sys.executable,
            "-c",
            _SYNC_PYTHON,
            str(raw_path),
            str(out_spec),
            str(out_source),
            str(out_rv),
            "https://example.invalid/api/openapi.json",
            release_tag,
            "api-v1",
            str(preserve_route_versions) if preserve_route_versions else "",
        ],
        check=True,
    )
    return json.loads(out_rv.read_text(encoding="utf-8"))


class SyncOpenAPIRouteVersionsTests(unittest.TestCase):
    def test_skips_preview_routes_and_stamps_when_graduating(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            td = Path(tmp)
            (td / "api.json").write_text(
                json.dumps(
                    {
                        "openapi": "3.1.0",
                        "paths": {
                            "/v1/existing/": {"get": {"responses": {"200": {}}}},
                        },
                    }
                ),
                encoding="utf-8",
            )
            (td / "route_versions.json").write_text("{}\n", encoding="utf-8")

            # 1. New preview routes (top-level and nested collection) are not stamped.
            rv1 = _run_sync_step(
                td,
                {
                    "openapi": "3.1.0",
                    "paths": {
                        "/v1/existing/": {"get": {"responses": {"200": {}}}},
                        "/v1/gateway/end-user-budgets/": {
                            "get": {"x-stability": "preview", "responses": {"200": {}}},
                        },
                        "/v1/gateway/end-users/{end_user_id}/budgets/": {
                            "get": {"x-stability": "preview", "responses": {"200": {}}},
                        },
                    },
                },
                "v2026-12-29.01",
            )
            self.assertEqual(rv1, {})

            # 2. Graduating preview -> beta and preview -> GA stamps the graduation release,
            #    while pre-existing routes stay unstamped and still-preview routes stay skipped.
            rv2 = _run_sync_step(
                td,
                {
                    "openapi": "3.1.0",
                    "paths": {
                        "/v1/existing/": {"get": {"responses": {"200": {}}}},
                        "/v1/gateway/end-user-budgets/": {
                            "get": {"responses": {"200": {}}},
                        },
                        "/v1/gateway/end-users/{end_user_id}/budgets/": {
                            "get": {"x-stability": "beta", "responses": {"200": {}}},
                        },
                        "/v1/gateway/still-preview/": {
                            "get": {"x-stability": "preview", "responses": {"200": {}}},
                        },
                    },
                },
                "v2027-01-15.01",
            )
            self.assertEqual(
                rv2,
                {
                    "GET /api/v1/gateway/end-user-budgets/": {"minimum_release": "v2027-01-15.01"},
                    "GET /api/v1/gateway/end-users/{end_user_id}/budgets/": {"minimum_release": "v2027-01-15.01"},
                },
            )

            # 3. Subsequent releases preserve the original graduation floor.
            rv3 = _run_sync_step(
                td,
                {
                    "openapi": "3.1.0",
                    "paths": {
                        "/v1/existing/": {"get": {"responses": {"200": {}}}},
                        "/v1/gateway/end-user-budgets/": {
                            "get": {"responses": {"200": {}}},
                        },
                        "/v1/gateway/end-users/{end_user_id}/budgets/": {
                            "get": {"responses": {"200": {}}},
                        },
                    },
                },
                "v2027-02-01.01",
            )
            self.assertEqual(rv3, rv2)


if __name__ == "__main__":
    unittest.main()
