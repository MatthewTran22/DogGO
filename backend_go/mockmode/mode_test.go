package mockmode

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestMockModeDisabledWhenUnset(t *testing.T) {
	t.Setenv("MOCK_MODE", "") // Restore any original value after the test.
	if err := os.Unsetenv("MOCK_MODE"); err != nil {
		t.Fatal(err)
	}
	if Enabled() || Validate() != nil {
		t.Fatal("an absent flag must disable mock mode without requiring configuration")
	}
}

func TestFlagRequiresExplicitOptInAndIsolatedDatabase(t *testing.T) {
	t.Setenv("MOCK_MODE", "false")
	if Enabled() || Validate() != nil {
		t.Fatal("mock mode must be off by default")
	}
	t.Setenv("MOCK_MODE", "true")
	t.Setenv("DATABASE_URL", "postgres://localhost/production")
	if Validate() == nil {
		t.Fatal("must reject a non-demo database")
	}
	t.Setenv("DATABASE_URL", "postgres://localhost/doggo_mock")
	if !Enabled() || Validate() != nil {
		t.Fatal("explicit flag with demo database must enable mock mode")
	}
	t.Setenv("MOCK_MODE", "yes")
	if Validate() == nil {
		t.Fatal("invalid flag must fail rather than silently changing behavior")
	}
}

func TestLocalOnly(t *testing.T) {
	handler := LocalOnly(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for host, want := range map[string]int{
		"localhost:8080": 204, "127.0.0.1:8080": 204, "[::1]:8080": 204,
		"doggo.ink": 403, "localhost.attacker.test": 403, "192.168.1.1": 403,
	} {
		r := httptest.NewRequest("GET", "http://localhost/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("host %s: got %d, want %d", host, w.Code, want)
		}
	}
}
