package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"watchemgo/handlers"
)

func TestMonitorAnalyticsRoutesAreReadOnly(t *testing.T) {
	identity := func(next http.HandlerFunc) http.HandlerFunc { return next }
	mux := http.NewServeMux()
	registerMonitorRoutes(
		mux,
		identity,
		identity,
		&handlers.MonitorPageHandler{},
		&handlers.EventsHandler{},
	)

	id := uuid.New().String()
	for _, path := range []string{
		"/api/monitors/" + id,
		"/api/monitors/" + id + "/events",
	} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			t.Run(method+" "+path, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				mux.ServeHTTP(recorder, httptest.NewRequest(method, path, nil))

				assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
				assert.True(t, strings.Contains(recorder.Header().Get("Allow"), http.MethodGet))
			})
		}
	}
}
