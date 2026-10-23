package mockmode

import (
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

func TestFlagRequiresExplicitOptIn(t *testing.T) {
	t.Setenv("MOCK_MODE", "false")
	if Enabled() || Validate() != nil {
		t.Fatal("mock mode must be off by default")
	}
	t.Setenv("MOCK_MODE", "true")
	t.Setenv("DATABASE_URL", "postgres://localhost/watchemgo")
	if !Enabled() || Validate() != nil {
		t.Fatal("explicit flag must enable mock mode with the normal local database")
	}
	t.Setenv("MOCK_MODE", "yes")
	if Validate() == nil {
		t.Fatal("invalid flag must fail rather than silently changing behavior")
	}
}
