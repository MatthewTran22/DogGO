// Package mockmode gates the credential-free local demo. It is disabled unless
// explicitly enabled with MOCK_MODE=true.
package mockmode

import (
	"fmt"
	"os"
)

func Enabled() bool { return os.Getenv("MOCK_MODE") == "true" }

func Validate() error {
	value := os.Getenv("MOCK_MODE")
	if value != "" && value != "true" && value != "false" {
		return fmt.Errorf("MOCK_MODE must be true or false")
	}
	return nil
}
