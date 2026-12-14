/*
Purpose:
This file implements Cross-Site Request Forgery (CSRF) protection middleware for GoStack.

Philosophy:
Stateful, cookie-session authenticated applications are vulnerable to CSRF attacks where malicious
third-party pages trigger unwanted mutations. Our CSRF middleware defends against this by generating
a unique, cryptographically secure token stored in the session, and checking all unsafe state-changing
methods (POST, PUT, DELETE, PATCH) for a matching token in request headers or POST form bodies.

Architecture:
Part of the auth package. Employs the standard http.Middleware functional onion hook.
Uses crypto/rand to generate 32-byte secure hexadecimal string tokens.

Choice:
We chose to synchronize the session token with an un-encrypted client cookie (XSRF-TOKEN) and check
both the "X-CSRF-Token" and "X-XSRF-TOKEN" headers plus the "_token" POST parameter to support
both standard HTML forms and Javascript-based API clients (Axios, Fetch).

Implementation:
- CSRF: middleware generator verifying CSRF tokens for mutating requests.
- generateCSRFToken: private cryptographic randomness helper.
*/
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	netHTTP "net/http"
	"os"
	"strings"

	"github.com/charledeon77/gostack-framework/framework/contract"
	"github.com/charledeon77/gostack-framework/framework/http"
)

// CSRF builds middleware that enforces Cross-Site Request Forgery protection.
// It matches tokens from the session against header/POST form parameters.
func CSRF(cookieName string) http.Middleware {
	if cookieName == "" {
		cookieName = "XSRF-TOKEN"
	}
	return func(ctx *http.Context, next http.NextHandler) error {
		// 1. Resolve session from request-scoped context
		sessVal := ctx.Get("session")
		if sessVal == nil {
			ctx.Writer.WriteHeader(netHTTP.StatusForbidden)
			_, _ = ctx.Writer.Write([]byte("CSRF Error: Session is uninitialized"))
			return nil
		}
		sess, ok := sessVal.(contract.Session)
		if !ok {
			ctx.Writer.WriteHeader(netHTTP.StatusForbidden)
			_, _ = ctx.Writer.Write([]byte("CSRF Error: Session is invalid"))
			return nil
		}

		// 2. Fetch or seed a unique CSRF token in the session
		tokenVal := sess.Get("csrf_token")
		var token string
		// F-048: safe type assertion to avoid panics on corrupted or non-string session values
		if str, ok := tokenVal.(string); ok && str != "" {
			token = str
		} else {
			var err error
			token, err = GenerateCSRFToken()
			if err != nil {
				ctx.Writer.WriteHeader(netHTTP.StatusInternalServerError)
				_, _ = ctx.Writer.Write([]byte("500 Internal Server Error: Failed to generate CSRF token"))
				return nil
			}
			sess.Set("csrf_token", token)
		}

		// Expose token to request context values for view builders / page forms
		ctx.Set("csrf_token", token)

		// Set companion XSRF cookie so frontend JS clients can read it.
		// Secure is enabled automatically in production, and for HTTPS/TLS requests in local/dev (SEC-02).
		isSecure := true
		appEnv := strings.ToLower(os.Getenv("APP_ENV"))
		if appEnv == "local" || appEnv == "development" {
			isSecure = ctx.Request.TLS != nil || ctx.Request.Header.Get("X-Forwarded-Proto") == "https"
		}
		netHTTP.SetCookie(ctx.Writer, &netHTTP.Cookie{
			Name:     cookieName,
			Value:    token,
			Path:     "/",
			HttpOnly: false,   // Readable by client scripts (standard pattern for Axios/SPAs)
			Secure:   isSecure, // Only send over HTTPS when available
			SameSite: netHTTP.SameSiteLaxMode, // Prevent cross-site delivery
		})

		// 3. Safe methods bypass validation check
		method := ctx.Request.Method
		if method == "GET" || method == "HEAD" || method == "OPTIONS" || method == "TRACE" {
			return next(ctx)
		}

		// 4. Validate token for mutations (POST, PUT, DELETE, PATCH)
		requestToken := ctx.Request.Header.Get("X-CSRF-Token")
		if requestToken == "" {
			requestToken = ctx.Request.Header.Get("X-XSRF-TOKEN")
		}
		if requestToken == "" {
			requestToken = ctx.Post("_token")
		}

		if requestToken == "" || subtle.ConstantTimeCompare([]byte(requestToken), []byte(token)) != 1 {
			ctx.Writer.WriteHeader(netHTTP.StatusForbidden)
			_, _ = ctx.Writer.Write([]byte("403 Forbidden - CSRF Token Verification Failed"))
			return nil
		}

		return next(ctx)
	}
}

// GenerateCSRFToken generates a cryptographically secure 32-byte hexadecimal CSRF token.
// B9: Returns an empty string and error instead of panicking on entropy failure.
func GenerateCSRFToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("csrf: failed to generate secure token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// RotateCSRFToken replaces the session's CSRF token with a freshly generated
// cryptographic token (PAR-14). Callers should invoke this on authentication
// state transitions such as login to prevent pre-auth CSRF token fixation.
func RotateCSRFToken(sess contract.Session) (string, error) {
	if sess == nil {
		return "", fmt.Errorf("csrf: cannot rotate token on nil session")
	}
	token, err := GenerateCSRFToken()
	if err != nil {
		return "", err
	}
	sess.Set("csrf_token", token)
	return token, nil
}
