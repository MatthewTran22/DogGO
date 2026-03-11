package encrypt

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	_ = os.Setenv("SESSION_SECRET", "test-secret-key")
	if err := Init(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func TestEncryptDecrypt_RoundTrip(t *testing.T) {
	plaintext := []byte("hello world")
	encoded, err := Encrypt(plaintext)
	require.NoError(t, err)

	decoded, err := Decrypt(encoded, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, plaintext, decoded)
}

func TestDecrypt_Expired(t *testing.T) {
	plaintext := []byte("hello")
	encoded, err := Encrypt(plaintext)
	require.NoError(t, err)

	// maxAge of 0 means any token is expired.
	_, err = Decrypt(encoded, 0)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "expired")
}

func TestDecryptNoTTL_IgnoresExpiry(t *testing.T) {
	plaintext := []byte("hello")
	encoded, err := Encrypt(plaintext)
	require.NoError(t, err)

	// Even with a token that would fail TTL check, DecryptNoTTL succeeds.
	decoded, err := DecryptNoTTL(encoded)
	require.NoError(t, err)
	assert.Equal(t, plaintext, decoded)
}

func TestDecryptNoTTL_BadBase64(t *testing.T) {
	_, err := DecryptNoTTL("not-valid-base64!!!")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "bad base64")
}

func TestDecryptNoTTL_TamperedCiphertext(t *testing.T) {
	encoded, err := Encrypt([]byte("hello"))
	require.NoError(t, err)

	// Tamper with the encoded data.
	tampered := encoded[:len(encoded)-2] + "XX"
	_, err = DecryptNoTTL(tampered)
	assert.Error(t, err)
}

func TestDecrypt_TooShort(t *testing.T) {
	_, err := Decrypt("AAAA", time.Hour)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "too short")
}

func TestEncrypt_UniquePerCall(t *testing.T) {
	// Two encryptions of the same plaintext produce different ciphertexts (random nonce).
	a, err := Encrypt([]byte("same"))
	require.NoError(t, err)
	b, err := Encrypt([]byte("same"))
	require.NoError(t, err)
	assert.NotEqual(t, a, b)
}
