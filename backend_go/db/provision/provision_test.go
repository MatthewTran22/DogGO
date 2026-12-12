package provision

import (
	"context"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidatePassword(t *testing.T) {
	require.ErrorContains(t, ValidatePassword(""), PasswordEnv+" is required")
	for _, bad := range []string{"has@symbol", "with space", "colon:pw", "slash/pw", "pct%20", "quote'"} {
		err := ValidatePassword(bad)
		require.ErrorContains(t, err, PasswordEnv+" may contain only", bad)
		assert.NotContains(t, err.Error(), bad, "errors must not echo the password")
	}
	require.NoError(t, ValidatePassword("Ok.pass_word~1-2"))
}

func TestPasswordFromEnv(t *testing.T) {
	t.Setenv(PasswordEnv, "")
	_, err := PasswordFromEnv()
	require.ErrorContains(t, err, PasswordEnv+" is required")

	t.Setenv(PasswordEnv, "bad@pw")
	_, err = PasswordFromEnv()
	require.ErrorContains(t, err, "may contain only")

	t.Setenv(PasswordEnv, "0123abcd")
	got, err := PasswordFromEnv()
	require.NoError(t, err)
	assert.Equal(t, "0123abcd", got)
}

func TestRoleURL(t *testing.T) {
	got, err := RoleURL("postgres://admin:super@db.internal:5433/app?sslmode=disable", "pw-1")
	require.NoError(t, err)
	assert.Equal(t, "postgres://doggo_app:pw-1@db.internal:5433/app?sslmode=disable", got)

	_, err = RoleURL("postgres://u:secret@%zz", "pw")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret", "errors must not echo a URL's password")
}

func TestAttributesAreLeastPrivilege(t *testing.T) {
	assert.Equal(t, "LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS", attributes)
}

func TestScramSHA256VerifierFormat(t *testing.T) {
	a, err := scramSHA256Verifier("pw")
	require.NoError(t, err)
	b, err := scramSHA256Verifier("pw")
	require.NoError(t, err)
	re := regexp.MustCompile(`^SCRAM-SHA-256\$4096:[A-Za-z0-9+/]{22}==\$[A-Za-z0-9+/]{43}=:[A-Za-z0-9+/]{43}=$`)
	assert.Regexp(t, re, a)
	assert.NotEqual(t, a, b, "every verifier gets a fresh salt")
	assert.NotContains(t, a, "pw")
}

// Error paths that fail before any connection is made.
func TestBootstrapFailsFastOnConfiguration(t *testing.T) {
	ctx := context.Background()
	require.ErrorContains(t, Bootstrap(ctx, "postgres://unused@127.0.0.1:1/unused", ""), PasswordEnv+" is required")
	require.ErrorContains(t, Bootstrap(ctx, "postgres://unused@127.0.0.1:1/unused", "bad pw"), "may contain only")

	err := Bootstrap(ctx, "postgres://u:secret@%zz", "good-pw")
	require.ErrorContains(t, err, "bootstrap")
	assert.NotContains(t, err.Error(), "secret", "errors must not echo a URL's password")
}
