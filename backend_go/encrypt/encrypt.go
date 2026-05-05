package encrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"time"
)

var gcm cipher.AEAD

// Init sets up AES-256-GCM encryption using the ENCRYPT_KEY env var.
// Falls back to SESSION_SECRET if ENCRYPT_KEY is not set.
// Must be called once at startup before Encrypt/Decrypt.
func Init() error {
	key := os.Getenv("ENCRYPT_KEY")
	if key == "" {
		key = os.Getenv("SESSION_SECRET")
	}
	if key == "" {
		return errors.New("encrypt: ENCRYPT_KEY or SESSION_SECRET environment variable is required")
	}

	// SHA-256 hash produces exactly 32 bytes for AES-256
	hash := sha256.Sum256([]byte(key))

	block, err := aes.NewCipher(hash[:])
	if err != nil {
		return err
	}

	gcm, err = cipher.NewGCM(block)
	if err != nil {
		return err
	}

	return nil
}

// Encrypt takes plaintext bytes and returns a base64url-encoded ciphertext.
// A unix timestamp is prepended so Decrypt can enforce expiry.
func Encrypt(plaintext []byte) (string, error) {
	return encryptWithAAD(plaintext, nil)
}

func encryptWithAAD(plaintext, aad []byte) (string, error) {
	if gcm == nil {
		return "", errors.New("encrypt: call Init() before Encrypt()")
	}

	// Prepend 8-byte big-endian unix timestamp for TTL
	ts := time.Now().Unix()
	payload := make([]byte, 8, 8+len(plaintext))
	for i := 7; i >= 0; i-- {
		payload[i] = byte(ts & 0xff)
		ts >>= 8
	}
	payload = append(payload, plaintext...)

	// Random nonce
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}

	// nonce is prepended to the ciphertext
	sealed := gcm.Seal(nonce, nonce, payload, aad)
	return base64.URLEncoding.EncodeToString(sealed), nil
}

// DecryptNoTTL takes a base64url-encoded ciphertext and returns the original
// plaintext without enforcing any time-based expiry. Use this for tokens
// whose lifecycle is managed externally (e.g., OAuth tokens).
func DecryptNoTTL(encoded string) ([]byte, error) {
	return decryptWithAAD(encoded, 0, false, nil)
}

// Decrypt takes a base64url-encoded ciphertext and returns the original
// plaintext. Tokens older than maxAge are rejected.
func Decrypt(encoded string, maxAge time.Duration) ([]byte, error) {
	return decryptWithAAD(encoded, maxAge, true, nil)
}

func decryptWithAAD(encoded string, maxAge time.Duration, checkTTL bool, aad []byte) ([]byte, error) {
	if gcm == nil {
		return nil, errors.New("encrypt: call Init() before Decrypt()")
	}

	data, err := base64.URLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("encrypt: bad base64 encoding")
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return nil, errors.New("encrypt: ciphertext too short")
	}

	nonce, ciphertext := data[:nonceSize], data[nonceSize:]

	payload, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, errors.New("encrypt: decryption failed — data was tampered with or wrong key")
	}

	if len(payload) < 8 {
		return nil, errors.New("encrypt: payload too short")
	}

	// Read timestamp and check expiry
	if checkTTL {
		var created int64
		for i := 0; i < 8; i++ {
			created = (created << 8) | int64(payload[i])
		}
		if time.Since(time.Unix(created, 0)) > maxAge {
			return nil, errors.New("encrypt: token expired")
		}
	}

	return payload[8:], nil
}
