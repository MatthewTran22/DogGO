package metrics

import (
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// ServeMetrics starts a dedicated Prometheus metrics HTTP server in the
// background. It reads METRICS_PORT from the environment, falling back to
// defaultPort. The addr parameter sets the listen address prefix (e.g.
// "0.0.0.0:" or ":"). Returns the *http.Server so the caller can shut it
// down gracefully.
func ServeMetrics(name, defaultPort, addr string) *http.Server {
	port := os.Getenv("METRICS_PORT")
	if port == "" {
		port = defaultPort
	}

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())

	srv := &http.Server{
		Addr:         addr + port,
		Handler:      mux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		log.Printf("%s: metrics on %s%s", name, addr, port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("metrics server error: %v", err)
		}
	}()

	return srv
}
