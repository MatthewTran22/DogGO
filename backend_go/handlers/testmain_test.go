package handlers

import (
	"os"
	"testing"

	"watchemgo/encrypt"
)

func TestMain(m *testing.M) {
	_ = os.Setenv("SESSION_SECRET", "test-secret-key")
	if err := encrypt.Init(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
