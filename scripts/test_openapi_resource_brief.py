#!/usr/bin/env python3
# Copyright Pydantic, Inc. 2025, 2026
# SPDX-License-Identifier: MPL-2.0
"""Unit tests for scripts/openapi-resource-brief.py."""

from __future__ import annotations

import importlib.util
import tempfile
import unittest
from pathlib import Path

MODULE_PATH = Path(__file__).with_name("openapi-resource-brief.py")
SPEC = importlib.util.spec_from_file_location("openapi_resource_brief", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
MOD = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(MOD)


SAMPLE_SPEC = {
    "paths": {
        "/v1/projects/{project_id}/variables/": {
            "get": {
                "operationId": "list_variables_v1_projects_project_id_variables_get",
                "summary": "List project variables",
                "x-stability": "ga",
                "parameters": [{"name": "project_id", "in": "path", "required": True}],
                "responses": {
                    "200": {
                        "content": {
                            "application/json": {
                                "schema": {
                                    "type": "array",
                                    "items": {"$ref": "#/components/schemas/VariableRead"},
                                }
                            }
                        }
                    }
                },
            },
            "post": {
                "operationId": "create_variable_v1_projects_project_id_variables_post",
                "summary": "Create a project variable",
                "x-stability": "beta",
                "parameters": [{"name": "project_id", "in": "path", "required": True}],
                "requestBody": {
                    "content": {
                        "application/json": {
                            "schema": {"$ref": "#/components/schemas/VariableCreate"}
                        }
                    }
                },
                "responses": {
                    "201": {
                        "content": {
                            "application/json": {
                                "schema": {"$ref": "#/components/schemas/VariableRead"}
                            }
                        }
                    }
                },
            },
        }
    },
    "components": {
        "schemas": {
            "VariableCreate": {
                "type": "object",
                "required": ["name", "value"],
                "properties": {
                    "name": {"type": "string"},
                    "value": {"$ref": "#/components/schemas/VariableValue"},
                },
            },
            "VariableRead": {
                "type": "object",
                "required": ["id", "name"],
                "properties": {
                    "id": {"type": "string"},
                    "name": {"type": "string"},
                },
            },
            "VariableValue": {
                "type": "object",
                "properties": {"raw": {"type": "string"}},
            },
        }
    },
}

SAMPLE_COVERAGE = {
    "ignored": {
        "GET /v1/projects/{project_id}/variables/": {
            "category": "not_yet_implemented",
            "reason": "Project variables resource is not yet implemented.",
        },
        "POST /v1/projects/{project_id}/variables/": {
            "category": "not_yet_implemented",
            "reason": "Project variables resource is not yet implemented.",
        },
        "GET /v1/usage/daily/": {
            "category": "read_only_reporting",
            "reason": "Read-only reporting.",
        },
    }
}

SAMPLE_ROUTE_VERSIONS = {
    "POST /api/v1/projects/{project_id}/variables/": {
        "minimum_release": "v2026-11-01.01",
    }
}


class OpenAPIResourceBriefTests(unittest.TestCase):
    def test_list_not_yet_implemented_filters_categories(self) -> None:
        out = MOD.list_not_yet_implemented(SAMPLE_COVERAGE, SAMPLE_SPEC)
        self.assertIn("GET /v1/projects/{project_id}/variables/", out)
        self.assertIn("POST /v1/projects/{project_id}/variables/", out)
        self.assertIn("(`beta`)", out)
        self.assertNotIn("/v1/usage/daily/", out)

    def test_build_brief_expands_refs_and_maps_go_methods(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            client_gen = Path(tmp) / "client.gen.go"
            client_gen.write_text(
                "func NewCreateVariableV1ProjectsProjectIdVariablesPostRequestWithBody() {}\n",
                encoding="utf-8",
            )
            brief = MOD.build_brief(
                spec=SAMPLE_SPEC,
                coverage=SAMPLE_COVERAGE,
                route_versions=SAMPLE_ROUTE_VERSIONS,
                client_gen=client_gen,
                path_prefix="/v1/projects/{project_id}/variables/",
                resource_name="logfire_project_variable",
            )
        self.assertIn("`logfire_project_variable`", brief)
        self.assertIn("`r.client.OpenAPI().CreateVariableV1ProjectsProjectIdVariablesPost(...)`", brief)
        self.assertIn("`v2026-11-01.01`", brief)
        self.assertIn("### `VariableCreate`", brief)
        self.assertIn("### `VariableRead`", brief)
        self.assertIn("### `VariableValue`", brief)
        self.assertIn("non-GA stability", brief)

    def test_build_brief_normalizes_api_prefix(self) -> None:
        brief = MOD.build_brief(
            spec=SAMPLE_SPEC,
            coverage=SAMPLE_COVERAGE,
            route_versions=SAMPLE_ROUTE_VERSIONS,
            client_gen=Path("/nonexistent"),
            path_prefix="/api/v1/projects/{project_id}/variables/",
            resource_name="logfire_project_variable",
        )
        self.assertIn("/v1/projects/{project_id}/variables/", brief)
        self.assertIn("### `VariableCreate`", brief)

    def test_build_brief_errors_on_unknown_prefix(self) -> None:
        with self.assertRaises(ValueError):
            MOD.build_brief(
                spec=SAMPLE_SPEC,
                coverage=SAMPLE_COVERAGE,
                route_versions={},
                client_gen=Path("/nonexistent"),
                path_prefix="/v1/does-not-exist/",
            )

    def test_build_brief_flags_preview_routes_as_unsupported(self) -> None:
        preview_spec = {
            "paths": {
                "/v1/gateway/end-user-budgets/": {
                    "get": {
                        "operationId": "list_end_user_budgets_get",
                        "summary": "List end-user budgets",
                        "x-stability": "preview",
                        "responses": {"200": {"description": "ok"}},
                    }
                }
            },
            "components": {"schemas": {}},
        }
        brief = MOD.build_brief(
            spec=preview_spec,
            coverage={"ignored": {}},
            route_versions={},
            client_gen=Path("/nonexistent"),
            path_prefix="/v1/gateway/end-user-budgets/",
            resource_name="logfire_gateway_end_user_budget",
        )
        self.assertIn("preview (skipped / unsupported by provider)", brief)
        self.assertNotIn("active / uncovered", brief)
        self.assertIn("Do not implement `preview` routes yet", brief)
        self.assertNotIn("Note non-GA stability", brief)


if __name__ == "__main__":
    unittest.main()
