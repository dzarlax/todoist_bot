package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
)

// APIKeyAuth returns middleware that requires header X-API-Key to match apiKey.
// When apiKey is empty, the middleware is a no-op (useful for local dev).
// The comparison takes the same time for every wrong key.
func APIKeyAuth(apiKey string) func(http.Handler) http.Handler {
	want := sha256.Sum256([]byte(apiKey))
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if apiKey == "" {
				next.ServeHTTP(w, r)
				return
			}
			got := sha256.Sum256([]byte(r.Header.Get("X-API-Key")))
			if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
