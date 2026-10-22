// Package mockmode gates the credential-free local demo. It is disabled unless
// explicitly enabled with MOCK_MODE=true.
package mockmode

import (
	"fmt"
	"net"
	"net/http"
	"os"
)

func Enabled() bool { return os.Getenv("MOCK_MODE") == "true" }

func Validate() error {
	value := os.Getenv("MOCK_MODE")
	if value == "" || value == "false" {
		return nil
	}
	if value != "true" {
		return fmt.Errorf("MOCK_MODE must be true or false")
	}
	return nil
}

// LocalOnly rejects non-loopback Host headers, including DNS rebinding hosts.
func LocalOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "mock mode is available only on localhost", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
