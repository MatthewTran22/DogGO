package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/dbtest"
	"watchemgo/db/provision"
)

// Missing configuration fails at once; an unreachable database would make
// run wait instead.
func TestRun_FailsFastOnConfiguration(t *testing.T) {
	ctx := context.Background()
	t.Setenv("DATABASE_URL", "postgres://unused@127.0.0.1:1/unused")
	t.Setenv(provision.PasswordEnv, "")
	require.ErrorContains(t, run(ctx), provision.PasswordEnv+" is required")

	t.Setenv(provision.PasswordEnv, "not a url-safe password")
	require.ErrorContains(t, run(ctx), "may contain only")

	t.Setenv(provision.PasswordEnv, dbtest.Password)
	t.Setenv("DATABASE_URL", "")
	require.ErrorContains(t, run(ctx), "DATABASE_URL is required")

	t.Setenv("DATABASE_URL", "postgres://u:secret@%zz")
	err := run(ctx)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret", "errors must not echo the URL's password")
}

// TestRun_SetsUpTheDatabase runs the deploy step twice against the test
// database: the second run is a no-op.
func TestRun_SetsUpTheDatabase(t *testing.T) {
	t.Setenv("DATABASE_URL", dbtest.SuperuserURL(t))
	t.Setenv(provision.PasswordEnv, dbtest.Password)
	require.NoError(t, run(context.Background()))
	require.NoError(t, run(context.Background()))
}
