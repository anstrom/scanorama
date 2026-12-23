// Package crypto provides AES-256-GCM encryption for sensitive stored values.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	keyEnvVar = "SCANORAMA_SECRET_KEY"
	keyBytes  = 32 // AES-256
)

// ErrMissingKey is safe to return to clients attempting to store credentials.
var ErrMissingKey = errors.New("SCANORAMA_SECRET_KEY is not configured. " +
	"Restore the original key for existing credentials or set a new 64-character hex key " +
	"(generate once with openssl rand -hex 32) and restart Scanorama")

func key() ([]byte, error) {
	raw, set := os.LookupEnv(keyEnvVar)
	if !set {
		return nil, ErrMissingKey
	}
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != keyBytes {
		return nil, errors.New("SCANORAMA_SECRET_KEY must contain exactly 64 hex characters")
	}
	return decoded, nil
}

// ValidateKey permits running without secret storage, but rejects a malformed key.
func ValidateKey() error {
	_, err := key()
	if errors.Is(err, ErrMissingKey) {
		return nil
	}
	return err
}

func newGCM() (cipher.AEAD, error) {
	k, err := key()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, fmt.Errorf("crypto: new cipher: %w", err)
	}
	return cipher.NewGCM(block)
}

// Encrypt encrypts plaintext using AES-256-GCM and returns a hex-encoded
// "nonce||ciphertext" string safe to store in a TEXT column.
// Returns "" for an empty plaintext (no-op, avoids storing encrypted empty strings).
func Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}

	gcm, err := newGCM()
	if err != nil {
		return "", err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("crypto: rand nonce: %w", err)
	}

	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return hex.EncodeToString(ciphertext), nil
}

// Decrypt decrypts a hex-encoded "nonce||ciphertext" string produced by Encrypt.
// Returns "" for an empty input.
func Decrypt(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}

	data, err := hex.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("crypto: decode hex: %w", err)
	}

	gcm, err := newGCM()
	if err != nil {
		return "", err
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return "", fmt.Errorf("crypto: ciphertext too short")
	}

	plaintext, err := gcm.Open(nil, data[:nonceSize], data[nonceSize:], nil)
	if err != nil {
		return "", fmt.Errorf("crypto: decrypt: %w", err)
	}

	return string(plaintext), nil
}
