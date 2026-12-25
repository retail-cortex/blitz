// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package remote

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"connectrpc.com/connect"
)

var (
	// ErrAuthRejected marks a permanent authentication/authorization failure
	// (401/403/invalid Slack token) that must stop retries immediately (Implements: REM-03).
	ErrAuthRejected = errors.New("remote authentication rejected")
	// ErrCertRevoked marks a revoked client or server TLS certificate that must
	// stop retries immediately (Implements: REM-03).
	ErrCertRevoked = errors.New("remote certificate revoked")
)

// HTTPStatusError records an HTTP failure status for permanent-error detection.
type HTTPStatusError struct {
	StatusCode int
	Body       string
}

// Error formats the HTTP status code and optional body summary.
func (e *HTTPStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("http %d: %s", e.StatusCode, e.Body)
	}
	return fmt.Sprintf("http %d", e.StatusCode)
}

var permanentErrorNeedles = []string{
	"certificate revoked",
	"cert revoked",
	"bad certificate",
	"unknown certificate authority",
	"invalid_auth",
	"token_revoked",
	"account_inactive",
	"not_authed",
	"missing_scope",
}

// IsPermanentError reports whether err must immediately stop reconnection loops
// with zero retries: 401, 403, revoked-cert, or permanent auth errors (Implements: REM-03).
func IsPermanentError(err error) bool {
	if err == nil {
		return false
	}
	return isPermanentAuthError(err) || isPermanentTLSError(err) || hasPermanentErrorMessage(err)
}

func isPermanentAuthError(err error) bool {
	if errors.Is(err, ErrUnauthenticated) ||
		errors.Is(err, ErrForbidden) ||
		errors.Is(err, ErrAuthRejected) ||
		errors.Is(err, ErrCertRevoked) {
		return true
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) && (httpErr.StatusCode == http.StatusUnauthorized || httpErr.StatusCode == http.StatusForbidden) {
		return true
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated, connect.CodePermissionDenied:
		return true
	}
	return false
}

func isPermanentTLSError(err error) bool {
	var unknownAuth x509.UnknownAuthorityError
	var certInvalid x509.CertificateInvalidError
	if errors.As(err, &unknownAuth) || errors.As(err, &certInvalid) {
		return true
	}
	var alertErr tls.AlertError
	if !errors.As(err, &alertErr) {
		return false
	}
	// TLS alerts: bad certificate (42), certificate revoked (44),
	// certificate expired (45), unknown CA (48), access denied (49).
	switch uint8(alertErr) {
	case 42, 44, 45, 48, 49:
		return true
	default:
		return false
	}
}

func hasPermanentErrorMessage(err error) bool {
	msg := strings.ToLower(err.Error())
	for _, needle := range permanentErrorNeedles {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}
