// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/oapi-codegen/nullable"
)

func TestFrontendApplicationLifecycleRequests(t *testing.T) {
	t.Parallel()

	const applications = "/api/v1/projects/project-id/frontend-applications/"
	requests := 0
	client := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch requests {
		case 1:
			requireRequest(t, r, http.MethodPost, applications)
			var in FrontendApplicationCreate
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Fatal(err)
			}
			env, envErr := in.Environment.Get()
			if in.Name != "browser" || envErr != nil || env != "production" || in.AdoptExistingServiceName == nil || !*in.AdoptExistingServiceName {
				t.Fatalf("unexpected create input: %+v", in)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"app-id","project_id":"project-id","name":"browser","service_namespace":null,"environment":"production","created_at":"2026-01-01T00:00:00Z","token_id":"token-1","token":"secret-1"}`))
		case 2:
			requireRequest(t, r, http.MethodGet, applications+"app-id/")
			_, _ = w.Write([]byte(`{"id":"app-id","project_id":"project-id","name":"browser","service_namespace":null,"environment":"production","created_at":"2026-01-01T00:00:00Z"}`))
		case 3:
			requireRequest(t, r, http.MethodPost, applications+"app-id/tokens/")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token_id":"token-2","description":"Issued to replace the previous token","status":"active","token":"secret-2","created_at":"2026-01-02T00:00:00Z","expires_at":null,"last_used_at":null}`))
		case 4:
			requireRequest(t, r, http.MethodGet, applications+"app-id/tokens/")
			if r.URL.Query().Get("limit") != "100" || r.URL.Query().Has("cursor") {
				t.Fatalf("unexpected token list query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"token-2","description":null,"status":"active","token":"secret-2","created_at":"2026-01-02T00:00:00Z","expires_at":null,"last_used_at":null}],"next_cursor":null}`))
		case 5:
			requireRequest(t, r, http.MethodPost, applications+"app-id/tokens/token-2/revoke/")
			w.WriteHeader(http.StatusNoContent)
		case 6:
			requireRequest(t, r, http.MethodDelete, applications+"app-id/")
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %d: %s %s", requests, r.Method, r.URL.EscapedPath())
		}
	})

	adopt := true
	created, err := client.CreateFrontendApplication(context.Background(), "project-id", FrontendApplicationCreate{
		Name:                     "browser",
		Environment:              nullable.NewNullableWithValue("production"),
		AdoptExistingServiceName: &adopt,
	})
	if err != nil || created.Token != "secret-1" {
		t.Fatalf("create: out=%+v err=%v", created, err)
	}
	application, err := client.GetFrontendApplication(context.Background(), "project-id", "app-id")
	if err != nil || application.Id != "app-id" {
		t.Fatalf("get: out=%+v err=%v", application, err)
	}
	token, err := client.CreateFrontendApplicationToken(context.Background(), "project-id", "app-id")
	if err != nil || token.TokenId != "token-2" || token.Status != "active" || token.CreatedAt != "2026-01-02T00:00:00Z" {
		t.Fatalf("create token: out=%+v err=%v", token, err)
	}
	tokens, err := client.ListFrontendApplicationTokens(context.Background(), "project-id", "app-id")
	if err != nil || len(tokens) != 1 {
		t.Fatalf("list tokens: out=%+v err=%v", tokens, err)
	}
	if secret, serr := tokens[0].Token.Get(); serr != nil || secret != "secret-2" {
		t.Fatalf("list tokens[0].Token = %q err=%v", secret, serr)
	}
	if err := client.RevokeFrontendApplicationToken(context.Background(), "project-id", "app-id", "token-2"); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteFrontendApplication(context.Background(), "project-id", "app-id"); err != nil {
		t.Fatal(err)
	}
}

func TestGetFrontendApplicationNotFound(t *testing.T) {
	t.Parallel()
	client := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<html>404 Not Found</html>"))
	})
	application, err := client.GetFrontendApplication(context.Background(), "project", "missing")
	if !IsNotFoundError(err) || application != nil {
		t.Fatalf("out=%+v err=%v, want 404 *APIError", application, err)
	}
}

func TestListFrontendApplications(t *testing.T) {
	t.Parallel()
	client := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		requireRequest(t, r, http.MethodGet, "/api/v1/projects/project-id/frontend-applications/")
		if r.URL.Query().Get("limit") != "100" {
			t.Fatalf("unexpected limit: %s", r.URL.RawQuery)
		}
		if r.URL.Query().Get("cursor") == "next page" {
			_, _ = w.Write([]byte(`{"data":[{"id":"app-2","project_id":"project-id","name":"admin","service_namespace":null,"environment":null,"created_at":"2026-01-02T00:00:00Z"}],"next_cursor":null}`))
			return
		}
		if r.URL.Query().Has("cursor") {
			t.Fatalf("unexpected cursor: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"app-id","project_id":"project-id","name":"browser","service_namespace":null,"environment":null,"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":"next page"}`))
	})
	applications, err := client.ListFrontendApplications(context.Background(), "project-id")
	if err != nil || len(applications) != 2 || applications[0].Name != "browser" || applications[1].Name != "admin" {
		t.Fatalf("out=%+v err=%v", applications, err)
	}
}

func TestListFrontendApplicationTokens(t *testing.T) {
	t.Parallel()
	client := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "100" {
			t.Fatalf("unexpected limit: %s", r.URL.RawQuery)
		}
		if r.URL.Query().Get("cursor") == "token cursor" {
			_, _ = w.Write([]byte(`{"data":[{"id":"active","description":null,"status":"active","token":"secret","created_at":"2026-01-02T00:00:00Z","expires_at":null,"last_used_at":null}],"next_cursor":null}`))
			return
		}
		if r.URL.Query().Has("cursor") {
			t.Fatalf("unexpected cursor: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"revoked","description":null,"status":"revoked","token":null,"created_at":"2026-01-01T00:00:00Z","expires_at":null,"last_used_at":null}],"next_cursor":"token cursor"}`))
	})
	tokens, err := client.ListFrontendApplicationTokens(context.Background(), "project-id", "app-id")
	if err != nil || len(tokens) != 2 || tokens[1].Id != "active" {
		t.Fatalf("out=%+v err=%v", tokens, err)
	}
	if secret, serr := tokens[1].Token.Get(); serr != nil || secret != "secret" {
		t.Fatalf("tokens[1].Token = %q err=%v", secret, serr)
	}
}

func TestCreateFrontendApplicationOmitsZeroOptionals(t *testing.T) {
	t.Parallel()
	var gotBody map[string]any
	client := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		requireRequest(t, r, http.MethodPost, "/api/v1/projects/project-id/frontend-applications/")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"app-id","project_id":"project-id","name":"browser","service_namespace":null,"environment":null,"created_at":"2026-01-01T00:00:00Z","token_id":"token-1","token":"secret-1"}`))
	})
	if _, err := client.CreateFrontendApplication(context.Background(), "project-id", FrontendApplicationCreate{Name: "browser"}); err != nil {
		t.Fatal(err)
	}
	if len(gotBody) != 1 || gotBody["name"] != "browser" {
		t.Fatalf("create body = %v, want only name=browser", gotBody)
	}
}
