// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"net/http"
	"strings"

	"github.com/oapi-codegen/nullable"
)

func (c *APIClient) openapiServer() string {
	return strings.TrimSuffix(c.BaseURL.String(), "/") + "/api/"
}

func (c *APIClient) runOpenAPI(
	ctx context.Context,
	build func(server string) (*http.Request, error),
	out any,
	expectedStatus ...int,
) (*http.Response, error) {
	server := c.openapiServer()
	resp, err := c.doRequest(ctx, func(reqCtx context.Context) (*http.Request, error) {
		req, err := build(server)
		if err != nil {
			return nil, err
		}
		return req.WithContext(reqCtx), nil
	}, expectedStatus...)
	if err != nil {
		return resp, err
	}
	return resp, decodeJSONResponse(resp, out)
}

func callOpenAPI[T any](
	ctx context.Context,
	c *APIClient,
	build func(server string) (*http.Request, error),
	expectedStatus ...int,
) (*T, error) {
	if len(expectedStatus) == 0 {
		expectedStatus = []int{http.StatusOK}
	}
	var out T
	if _, err := c.runOpenAPI(ctx, build, &out, expectedStatus...); err != nil {
		return nil, err
	}
	return &out, nil
}

// createOpenAPI sends a non-idempotent OpenAPI POST request with automatic retries disabled.
func createOpenAPI[T any](
	ctx context.Context,
	c *APIClient,
	build func(server string) (*http.Request, error),
	expectedStatus ...int,
) (*T, error) {
	if len(expectedStatus) == 0 {
		expectedStatus = []int{http.StatusCreated}
	}
	return callOpenAPI[T](disableAutomaticRetries(ctx), c, build, expectedStatus...)
}

func listOpenAPI[T any](
	ctx context.Context,
	c *APIClient,
	build func(server string) (*http.Request, error),
) ([]T, error) {
	out, err := callOpenAPI[[]T](ctx, c, build, http.StatusOK)
	if err != nil {
		return nil, err
	}
	return *out, nil
}

// findOneOpenAPI fetches a single-item filtered page via a generated OpenAPI
// list endpoint. Collection routes have no 404 of their own, so a 404 is
// translated into an EndpointUnavailableError for minimumRelease.
func findOneOpenAPI[P any, T any](
	ctx context.Context,
	c *APIClient,
	collection, minimumRelease, notFoundMessage string,
	build func(server string) (*http.Request, error),
	items func(*P) []T,
) (*T, error) {
	page, err := callOpenAPI[P](ctx, c, build, http.StatusOK)
	if err != nil {
		return nil, unavailableIfNotFound(err, http.MethodGet, collection, minimumRelease, "")
	}
	found := items(page)
	if len(found) == 0 {
		return nil, &APIError{
			StatusCode: http.StatusNotFound,
			Message:    notFoundMessage,
		}
	}
	return &found[0], nil
}

func (c *APIClient) execOpenAPI(
	ctx context.Context,
	build func(server string) (*http.Request, error),
) error {
	_, err := c.runOpenAPI(ctx, build, nil, http.StatusNoContent)
	return err
}

func identity[T any](v T) T { return v }

func nullableStringPtr[T ~string](n nullable.Nullable[T]) *string {
	v, err := n.Get()
	if err != nil {
		return nil
	}
	s := string(v)
	return &s
}

func nullableOptionalEnum[T ~string](p *string) nullable.Nullable[T] {
	if p == nil {
		return nil
	}
	return nullable.NewNullableWithValue(T(*p))
}

func nullableInt64Ptr(n nullable.Nullable[int]) *int64 {
	v, err := n.Get()
	if err != nil {
		return nil
	}
	i := int64(v)
	return &i
}

func nullableOptionalInt(p *int64) nullable.Nullable[int] {
	if p == nil {
		return nil
	}
	return nullable.NewNullableWithValue(int(*p))
}

func nullablePtr[T any](n nullable.Nullable[T]) *T {
	v, err := n.Get()
	if err != nil {
		return nil
	}
	return &v
}

func nullableFromOptionalPtr[T any](p *T) nullable.Nullable[T] {
	if p == nil {
		return nil
	}
	return nullable.NewNullableWithValue(*p)
}

func nullableFromClearedPtr[In, Out any](p *In, conv func(In) Out) nullable.Nullable[Out] {
	if p == nil {
		return nullable.NewNullNullable[Out]()
	}
	return nullable.NewNullableWithValue(conv(*p))
}

func nullableFromTriState[In, Out any](f NullableField[In], conv func(In) Out) nullable.Nullable[Out] {
	if !f.set {
		return nil
	}
	if f.Value == nil {
		return nullable.NewNullNullable[Out]()
	}
	return nullable.NewNullableWithValue(conv(*f.Value))
}
