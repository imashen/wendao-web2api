//go:build !windows

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func protectorName() string {
	return "aes-256-gcm"
}

func cacheKey() ([]byte, error) {
	if configured := strings.TrimSpace(os.Getenv("WENDAO_CACHE_KEY")); configured != "" {
		if decoded, err := base64.StdEncoding.DecodeString(configured); err == nil && len(decoded) == 32 {
			return decoded, nil
		}
		sum := sha256.Sum256([]byte(configured))
		return sum[:], nil
	}

	keyPath := filepath.Join(configDirectory(), "cache.key")
	if raw, err := os.ReadFile(keyPath); err == nil {
		decoded, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if decodeErr != nil || len(decoded) != 32 {
			return nil, fmt.Errorf("invalid cache key file")
		}
		return decoded, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, err
	}
	encoded := base64.StdEncoding.EncodeToString(key) + "\n"
	if err := os.WriteFile(keyPath, []byte(encoded), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func protectSecret(value []byte) ([]byte, error) {
	key, err := cacheKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return append([]byte{1}, gcm.Seal(nonce, nonce, value, nil)...), nil
}

func unprotectSecret(value []byte) ([]byte, error) {
	if len(value) < 2 || value[0] != 1 {
		return nil, fmt.Errorf("unsupported encrypted cache version")
	}
	key, err := cacheKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	payload := value[1:]
	if len(payload) < gcm.NonceSize() {
		return nil, fmt.Errorf("encrypted cache is truncated")
	}
	nonce := payload[:gcm.NonceSize()]
	return gcm.Open(nil, nonce, payload[gcm.NonceSize():], nil)
}
