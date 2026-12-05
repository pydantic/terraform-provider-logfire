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

	const applications = "/api/v1/projects/" + testClientProjectID + "/frontend-applications/"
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
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + testClientAppID + `","project_id":"` + testClientProjectID + `","name":"browser","service_namespace":null,"environment":"production","created_at":"2026-01-01T00:00:00Z","token_id":"` + testClientTokenID1 + `","token":"secret-1"}`))
		case 2:
			requireRequest(t, r, http.MethodGet, applications+testClientAppID+"/")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"` + testClientAppID + `","project_id":"` + testClientProjectID + `","name":"browser","service_namespace":null,"environment":"production","created_at":"2026-01-01T00:00:00Z"}`))
		case 3:
			requireRequest(t, r, http.MethodPost, applications+testClientAppID+"/tokens/")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token_id":"` + testClientTokenID2 + `","description":"Issued to replace the previous token","status":"active","token":"secret-2","created_at":"2026-01-02T00:00:00Z","expires_at":null,"last_used_at":null}`))
		case 4:
			requireRequest(t, r, http.MethodGet, applications+testClientAppID+"/tokens/")
			if r.URL.Query().Get("limit") != "100" || r.URL.Query().Has("cursor") {
				t.Fatalf("unexpected token list query: %s", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"` + testClientTokenID2 + `","description":null,"status":"active","token":"secret-2","created_at":"2026-01-02T00:00:00Z","expires_at":null,"last_used_at":null}],"next_cursor":null}`))
		case 5:
			requireRequest(t, r, http.MethodPost, applications+testClientAppID+"/tokens/"+testClientTokenID2+"/revoke/")
			w.WriteHeader(http.StatusNoContent)
		case 6:
			requireRequest(t, r, http.MethodDelete, applications+testClientAppID+"/")
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request %d: %s %s", requests, r.Method, r.URL.EscapedPath())
		}
	})

	adopt := true
	created, err := client.CreateFrontendApplication(context.Background(), testClientProjectID, FrontendApplicationCreate{
		Name:                     "browser",
		Environment:              nullable.NewNullableWithValue("production"),
		AdoptExistingServiceName: &adopt,
	})
	if err != nil || created.Token != "secret-1" {
		t.Fatalf("create: out=%+v err=%v", created, err)
	}
	application, err := client.GetFrontendApplication(context.Background(), testClientProjectID, testClientAppID)
	if err != nil || application.Id != testClientAppID {
		t.Fatalf("get: out=%+v err=%v", application, err)
	}
	token, err := client.CreateFrontendApplicationToken(context.Background(), testClientProjectID, testClientAppID)
	if err != nil || token.TokenId != testClientTokenID2 || token.Status != "active" || token.CreatedAt != "2026-01-02T00:00:00Z" {
		t.Fatalf("create token: out=%+v err=%v", token, err)
	}
	tokens, err := client.ListFrontendApplicationTokens(context.Background(), testClientProjectID, testClientAppID)
	if err != nil || len(tokens) != 1 {
		t.Fatalf("list tokens: out=%+v err=%v", tokens, err)
	}
	if secret, serr := tokens[0].Token.Get(); serr != nil || secret != "secret-2" {
		t.Fatalf("list tokens[0].Token = %q err=%v", secret, serr)
	}
	if err := client.RevokeFrontendApplicationToken(context.Background(), testClientProjectID, testClientAppID, testClientTokenID2); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteFrontendApplication(context.Background(), testClientProjectID, testClientAppID); err != nil {
		t.Fatal(err)
	}
}

func TestGetFrontendApplicationNotFound(t *testing.T) {
	t.Parallel()
	client := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<html>404 Not Found</html>"))
	})
	application, err := client.GetFrontendApplication(context.Background(), testClientProjectID, testClientAppID)
	if !IsNotFoundError(err) || application != nil {
		t.Fatalf("out=%+v err=%v, want 404 *APIError", application, err)
	}
}

func TestListFrontendApplications(t *testing.T) {
	t.Parallel()
	client := newServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		requireRequest(t, r, http.MethodGet, "/api/v1/projects/"+testClientProjectID+"/frontend-applications/")
		if r.URL.Query().Get("limit") != "100" {
			t.Fatalf("unexpected limit: %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("cursor") == "next page" {
			_, _ = w.Write([]byte(`{"data":[{"id":"` + testClientAppID2 + `","project_id":"` + testClientProjectID + `","name":"admin","service_namespace":null,"environment":null,"created_at":"2026-01-02T00:00:00Z"}],"next_cursor":null}`))
			return
		}
		if r.URL.Query().Has("cursor") {
			t.Fatalf("unexpected cursor: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"` + testClientAppID + `","project_id":"` + testClientProjectID + `","name":"browser","service_namespace":null,"environment":null,"created_at":"2026-01-01T00:00:00Z"}],"next_cursor":"next page"}`))
	})
	applications, err := client.ListFrontendApplications(context.Background(), testClientProjectID)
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
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("cursor") == "token cursor" {
			_, _ = w.Write([]byte(`{"data":[{"id":"` + testClientTokenID2 + `","description":null,"status":"active","token":"secret","created_at":"2026-01-02T00:00:00Z","expires_at":null,"last_used_at":null}],"next_cursor":null}`))
			return
		}
		if r.URL.Query().Has("cursor") {
			t.Fatalf("unexpected cursor: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"` + testClientTokenID1 + `","description":null,"status":"revoked","token":null,"created_at":"2026-01-01T00:00:00Z","expires_at":null,"last_used_at":null}],"next_cursor":"token cursor"}`))
	})
	tokens, err := client.ListFrontendApplicationTokens(context.Background(), testClientProjectID, testClientAppID)
	if err != nil || len(tokens) != 2 || tokens[1].Id != testClientTokenID2 {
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
		requireRequest(t, r, http.MethodPost, "/api/v1/projects/"+testClientProjectID+"/frontend-applications/")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"` + testClientAppID + `","project_id":"` + testClientProjectID + `","name":"browser","service_namespace":null,"environment":null,"created_at":"2026-01-01T00:00:00Z","token_id":"` + testClientTokenID1 + `","token":"secret-1"}`))
	})
	if _, err := client.CreateFrontendApplication(context.Background(), testClientProjectID, FrontendApplicationCreate{Name: "browser"}); err != nil {
		t.Fatal(err)
	}
	if len(gotBody) != 1 || gotBody["name"] != "browser" {
		t.Fatalf("create body = %v, want only name=browser", gotBody)
	}
}
