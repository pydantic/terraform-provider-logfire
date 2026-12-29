#!/usr/bin/env python3
# Copyright Pydantic, Inc. 2025, 2026
# SPDX-License-Identifier: MPL-2.0
"""Unit tests for scripts/openapi-diff-summary.py."""

from __future__ import annotations

import importlib.util
import unittest
from pathlib import Path

_SCRIPT_PATH = Path(__file__).with_name("openapi-diff-summary.py")
_SPEC = importlib.util.spec_from_file_location("openapi_diff_summary", _SCRIPT_PATH)
assert _SPEC is not None and _SPEC.loader is not None
_MOD = importlib.util.module_from_spec(_SPEC)
_SPEC.loader.exec_module(_MOD)


class OpenAPIDiffSummaryTest(unittest.TestCase):
    def test_categorizes_endpoints_schemas_and_route_versions(self) -> None:
        base = {
            "paths": {
                "/v1/items/": {
                    "get": {"responses": {"200": {"description": "ok"}}},
                    "post": {
                        "x-stability": "beta",
                        "responses": {"201": {"description": "created"}},
                    },
                },
                "/v1/legacy/": {
                    "get": {"responses": {"200": {"description": "ok"}}},
                },
                "/v1/graduating/": {
                    "get": {"x-stability": "preview", "responses": {"200": {"description": "ok"}}},
                    "post": {"x-stability": "preview", "responses": {"201": {"description": "created"}}},
                },
                "/v1/old/": {
                    "delete": {"responses": {"204": {"description": "deleted"}}},
                },
            },
            "components": {
                "schemas": {
                    "Keep": {"type": "object"},
                    "Changed": {"type": "object", "properties": {"a": {"type": "string"}}},
                    "Dropped": {"type": "string"},
                }
            },
        }
        head = {
            "paths": {
                "/v1/items/": {
                    "get": {
                        "parameters": [{"name": "cursor", "in": "query"}],
                        "responses": {"200": {"description": "ok"}},
                    },
                    "post": {"responses": {"201": {"description": "created"}}},
                },
                "/v1/legacy/": {
                    "get": {"deprecated": True, "responses": {"200": {"description": "ok"}}},
                },
                "/v1/graduating/": {
                    "get": {"x-stability": "beta", "responses": {"200": {"description": "ok"}}},
                    "post": {"responses": {"201": {"description": "created"}}},
                },
                "/v1/widgets/": {
                    "post": {"responses": {"201": {"description": "created"}}},
                },
                "/v1/experiments/": {
                    "get": {"x-stability": "beta", "responses": {"200": {"description": "ok"}}},
                },
                "/v1/preview-budgets/": {
                    "get": {"x-stability": "preview", "responses": {"200": {"description": "ok"}}},
                },
            },
            "components": {
                "schemas": {
                    "Keep": {"type": "object"},
                    "Changed": {"type": "object", "properties": {"a": {"type": "integer"}}},
                    "Added": {"type": "string"},
                }
            },
        }

        out = _MOD.summarize(
            base,
            head,
            base_tag="v2026-12-03.01",
            head_tag="v2026-12-06.01",
            base_route_versions={"GET /api/v1/items/": {"minimum_release": "v2026-12-01.01"}},
            head_route_versions={
                "GET /api/v1/items/": {"minimum_release": "v2026-12-01.01"},
                "POST /api/v1/widgets/": {"minimum_release": "v2026-12-06.01"},
            },
        )

        self.assertIn("### OpenAPI Changes (`v2026-12-03.01` → `v2026-12-06.01`)", out)
        self.assertIn("**Added GA endpoints (1):**\n- `POST /v1/widgets/`", out)
        self.assertIn("**Promoted to GA (2):**\n- `POST /v1/graduating/` (`preview` → `ga`)\n- `POST /v1/items/` (`beta` → `ga`)", out)
        self.assertIn("**Stability changes (1):**\n- `GET /v1/graduating/` (`preview` → `beta`)", out)
        self.assertIn("**Added beta endpoints (1):**\n- `GET /v1/experiments/` (`beta`)", out)
        self.assertIn("**Added preview endpoints (1):**\n- `GET /v1/preview-budgets/` (`preview`)", out)
        self.assertIn("**Removed endpoints (1):**\n- `DELETE /v1/old/`", out)
        self.assertIn("**Newly deprecated endpoints (1):**\n- `GET /v1/legacy/`", out)
        self.assertIn("**Modified endpoints (1):**\n- `GET /v1/items/` (parameters)", out)
        self.assertIn("**Added schemas (1):**\n- `Added`", out)
        self.assertIn("**Removed schemas (1):**\n- `Dropped`", out)
        self.assertIn("**Modified schemas (1):**\n- `Changed`", out)
        self.assertIn("**New `route_versions.json` entries (1):**\n- `POST /api/v1/widgets/` (min `v2026-12-06.01`)", out)

    def test_unclassified_security_schemes_and_truncation(self) -> None:
        base = {"paths": {"/v1/x/": {"get": {"summary": "old", "responses": {"200": {}}}}}, "components": {"schemas": {}}}
        head = {"paths": {"/v1/x/": {"get": {"summary": "new", "responses": {"200": {}}}}}, "components": {"schemas": {}}}
        out = _MOD.summarize(base, head, head_tag="v2026-12-06.01")
        self.assertIn("Unclassified OpenAPI changes", out)

        sec_base = {"paths": {}, "components": {"securitySchemes": {"Bearer": {"type": "http", "scheme": "bearer"}, "Legacy": {"type": "apiKey"}}}}
        sec_head = {"paths": {}, "components": {"securitySchemes": {"Bearer": {"type": "http", "scheme": "bearer", "bearerFormat": "JWT"}, "OAuth": {"type": "oauth2"}}}}
        out_sec = _MOD.summarize(sec_base, sec_head)
        self.assertIn("**Added security schemes (1):**\n- `OAuth`", out_sec)
        self.assertIn("**Removed security schemes (1):**\n- `Legacy`", out_sec)
        self.assertIn("**Modified security schemes (1):**\n- `Bearer`", out_sec)

        many_schemas = {f"S{i:02d}": {"type": "string"} for i in range(35)}
        out_many = _MOD.summarize({"paths": {}, "components": {"schemas": {}}}, {"paths": {}, "components": {"schemas": many_schemas}})
        self.assertIn("**Added schemas (35):**", out_many)
        self.assertIn("- … and 5 more", out_many)


if __name__ == "__main__":
    unittest.main()
