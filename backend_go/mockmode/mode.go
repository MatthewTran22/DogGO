// Package mockmode gates the credential-free local demo. Normal builds cannot
// enable it, even if an operator accidentally sets MOCK_MODE=true.
package mockmode

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
)

func Enabled() bool { return compiled && os.Getenv("MOCK_MODE") == "true" }

func Validate() error {
	value := os.Getenv("MOCK_MODE")
	if value == "" || value == "false" {
		return nil
	}
	if value != "true" {
		return fmt.Errorf("MOCK_MODE must be true or false")
	}
	if !compiled {
		return fmt.Errorf("MOCK_MODE requires a local build with -tags mock; use scripts/mock.sh")
	}
	u, err := url.Parse(os.Getenv("DATABASE_URL"))
	if err != nil || u.Path != "/doggo_mock" {
		return fmt.Errorf("MOCK_MODE requires the isolated doggo_mock database")
	}
	return nil
}

// LocalOnly rejects non-loopback Host headers, including DNS rebinding hosts.
// Compose also publishes only the proxy, bound to 127.0.0.1.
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
