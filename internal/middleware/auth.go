package middleware

import (
	"crypto/subtle"
	"net/http"
)

// APIKeyAuth returns middleware that requires header X-API-Key to match apiKey.
// When apiKey is empty, the middleware is a no-op (useful for local dev).
// The comparison time does not depend on how much of a wrong key is right.
func APIKeyAuth(apiKey string) func(http.Handler) http.Handler {
	want := []byte(apiKey)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if apiKey == "" {
				next.ServeHTTP(w, r)
				return
			}
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-API-Key")), want) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
