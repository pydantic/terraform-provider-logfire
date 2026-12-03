// Copyright Pydantic, Inc. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

type redactedSecretsContextKey struct{}

// WithRedactedSecrets attaches write-only secret values (copied by value) to
// ctx so any API or transport error returned from requests using ctx
// automatically scrubs them.
func WithRedactedSecrets(ctx context.Context, secrets ...*string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	var collected []string
	if existing, ok := ctx.Value(redactedSecretsContextKey{}).([]string); ok {
		collected = append(collected, existing...)
	}
	for _, s := range secrets {
		if s != nil && *s != "" {
			collected = append(collected, *s)
		}
	}
	if len(collected) == 0 {
		return ctx
	}
	return context.WithValue(ctx, redactedSecretsContextKey{}, collected)
}

func redactError(ctx context.Context, err error) error {
	if err == nil || ctx == nil {
		return err
	}
	values, _ := ctx.Value(redactedSecretsContextKey{}).([]string)
	if len(values) == 0 {
		return err
	}
	ptrs := make([]*string, len(values))
	for i := range values {
		ptrs[i] = &values[i]
	}
	return redactSecrets(err, ptrs...)
}

// redactSecrets removes write-only secrets from an error. An upstream error
// body can repeat the request, so a secret can appear in the API error text.
func redactSecrets(err error, secrets ...*string) error {
	if err == nil {
		return nil
	}
	var forms []string
	for _, secret := range secrets {
		if secret != nil && *secret != "" {
			forms = append(forms, secretForms(*secret)...)
		}
	}
	if len(forms) == 0 {
		return err
	}
	var apiError *APIError
	if errors.As(err, &apiError) {
		message := apiError.Message
		// The client cuts a long error body before this runs, so the body can
		// end in the first part of a secret.
		body, cut := strings.CutSuffix(message, truncatedSuffix)
		message = redactForms(body, forms, cut)
		if cut {
			message += truncatedSuffix
		}
		return &APIError{StatusCode: apiError.StatusCode, Message: message, BackendVersion: apiError.BackendVersion}
	}
	if text := err.Error(); redactForms(text, forms, false) != text {
		return errors.New(redactForms(text, forms, false))
	}
	return err
}

// secretForms returns the texts that an error body can hold for a secret: the
// secret itself, and the secret inside a JSON string. Python writes JSON
// without HTML escaping and Go writes it with HTML escaping, so both forms are
// in the list.
func secretForms(secret string) []string {
	forms := []string{secret}
	for _, escapeHTML := range []bool{false, true} {
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(escapeHTML)
		_ = encoder.Encode(secret)
		// The encoder writes the string in quotes and then a newline. Only
		// these outer characters go, because the secret itself can end in a quote.
		quoted := bytes.TrimSuffix(encoded.Bytes(), []byte("\n"))
		if form := string(quoted[1 : len(quoted)-1]); !slices.Contains(forms, form) {
			forms = append(forms, form)
		}
	}
	return forms
}

// redactForms replaces each run of text that is part of a form with one
// "<redacted>". If cut is true, the text ends where the client cut the body.
// The longest first part of a form that ends the text is then also redacted.
func redactForms(text string, forms []string, cut bool) string {
	hidden := make([]bool, len(text))
	for _, form := range forms {
		for start := 0; start < len(text); {
			i := strings.Index(text[start:], form)
			if i < 0 {
				break
			}
			for j := start + i; j < start+i+len(form); j++ {
				hidden[j] = true
			}
			// Occurrences can overlap, so the search goes on from the next byte.
			start += i + 1
		}
	}
	if cut {
		longest := 0
		for _, form := range forms {
			for n := len(form) - 1; n > longest; n-- {
				if strings.HasSuffix(text, form[:n]) {
					longest = n
					break
				}
			}
		}
		for j := len(text) - longest; j < len(text); j++ {
			hidden[j] = true
		}
	}
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if !hidden[i] {
			out.WriteByte(text[i])
			continue
		}
		out.WriteString("<redacted>")
		for i+1 < len(text) && hidden[i+1] {
			i++
		}
	}
	return out.String()
}
