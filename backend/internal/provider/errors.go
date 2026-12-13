package provider

import (
	"errors"
	"fmt"
)

// Sentinel causes. Python distinguishes outcomes by exception type and message
// (ValueError vs requests.HTTPError); Go callers get one of these through
// errors.Is so the taxonomy survives without inspecting strings.
var (
	// ErrNotFound: the list, user or resource does not exist (HTTP 404).
	ErrNotFound = errors.New("not found")
	// ErrAuth: the configured credentials were rejected (HTTP 401).
	ErrAuth = errors.New("authentication failed")
	// ErrInvalidListID: the list identifier could not be parsed, or the
	// provider is misconfigured (Python's ValueError).
	ErrInvalidListID = errors.New("invalid list identifier")
	// ErrGraphQL: AniList returned a GraphQL "errors" array.
	ErrGraphQL = errors.New("graphql errors")
	// ErrUnexpectedStatus: any other non-2xx HTTP status.
	ErrUnexpectedStatus = errors.New("unexpected HTTP status")
	// ErrImdbBlocked: IMDb served an AWS WAF challenge or its short-body bot
	// check. The direct-HTTP provider has no browser fallback, so callers see
	// this sentinel while the package-wide cool-down is in effect.
	ErrImdbBlocked = errors.New("imdb direct fetch blocked")
)

// HTTPError is one failed HTTP request. Message carries the Python-style text;
// Err is the sentinel errors.Is matches on.
type HTTPError struct {
	Provider   string
	StatusCode int
	Message    string
	Err        error
}

func (e *HTTPError) Error() string { return e.Message }

// Unwrap exposes the sentinel to errors.Is.
func (e *HTTPError) Unwrap() error { return e.Err }

// newHTTPError builds an HTTPError with a provider-prefixed message.
func newHTTPError(provider string, status int, cause error, message string, args ...any) *HTTPError {
	return &HTTPError{
		Provider:   provider,
		StatusCode: status,
		Message:    fmt.Sprintf(message, args...),
		Err:        cause,
	}
}
