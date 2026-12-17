package xcrypto

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"

	"golang.org/x/crypto/chacha20poly1305"

	"xsi/internal/xstring"
	"xsi/models"
)

const (
	keyLength     = 51
	charset       = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	EncryptionKey = "0123XABC89ABCDEF0123456789ABBASE"
)

func Encrypt(plaintext string, encryptionKey string) (string, error) {
	encryptionKey = getEncryptionKey(encryptionKey)
	aead, err := chacha20poly1305.NewX([]byte(encryptionKey))
	if err != nil {
		return "", err
	}

	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}

	ciphertext := aead.Seal(nil, nonce, []byte(plaintext), nil)

	result := make([]byte, len(nonce)+len(ciphertext))
	copy(result[:], nonce)
	copy(result[len(nonce):], ciphertext)

	return base64.URLEncoding.EncodeToString(result), nil
}

func Decrypt(encrypted string, encryptionKey string) (string, error) {
	if encrypted == "" {
		return "", fmt.Errorf("encrypted string is empty")
	}

	encryptionKey = getEncryptionKey(encryptionKey)
	aead, err := chacha20poly1305.NewX([]byte(encryptionKey))
	if err != nil {
		return "", fmt.Errorf("failed to create cipher: %w", err)
	}

	enc, err := base64.URLEncoding.DecodeString(encrypted)
	if err != nil {
		return "", fmt.Errorf("failed to decode base64: %w", err)
	}

	minLength := chacha20poly1305.NonceSizeX + aead.Overhead()
	if len(enc) < minLength {
		return "", fmt.Errorf("invalid encrypted data: too short (got %d bytes, need at least %d)",
			len(enc), minLength)
	}

	nonce, ciphertext := enc[:chacha20poly1305.NonceSizeX], enc[chacha20poly1305.NonceSizeX:]

	plaintext, err := aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("failed to decrypt: %w", err)
	}

	return string(plaintext), nil
}

func getEncryptionKey(key string) string {
	return key[len(key)-32:]
}

func GenerateEncryptionKey() string {
	key := make([]byte, 32)

	for i := range key {
		key[i] = GetRandomChar()
	}

	return string(key)
}

func GenerateKey(prefix string, length ...int) string {
	l := keyLength
	if len(length) > 0 {
		l = length[0]
	}

	randomChars := make([]byte, l-len(prefix))
	for i := range randomChars {
		randomChars[i] = GetRandomChar()
	}

	return prefix + string(randomChars)
}

func GetRandomChar() byte {
	char, _ := rand.Int(rand.Reader, big.NewInt(int64(len(charset))))
	return charset[char.Int64()]
}

func GetLastNChars(input string, n int) string {
	return input[len(input)-n:]
}

func GenerateRandomString(length int) string {
	b := make([]byte, length)
	for i := range b {
		b[i] = GetRandomChar()
	}
	return string(b)
}

func DecryptKeys(keys []*models.Key, encryptionKey string) {
	for i := 0; i < len(keys); i++ {
		if keys[i] == nil {
			continue
		}

		decryptedKey, err := Decrypt(keys[i].SecretKey, encryptionKey)
		if err != nil {
			keys[i].SecretKey = ""
		} else {
			keys[i].SecretKey = decryptedKey
		}
		if keys[i].Provider != "" && keys[i].ParsedURL == nil {
			keys[i].ParsedURL, _ = xstring.ParseHTTPURL(keys[i].Provider)
		}
		if keys[i].Config != nil {
			keys[i].Config = DecryptKeyConfig(keys[i].Config, encryptionKey)
		}
	}
}

func DecryptKeyConfig(config models.ConfigMap, encryptionKey string) models.ConfigMap {
	if config == nil || len(config) == 0 {
		return config
	}

	providerType := config.ProviderType()

	switch providerType {
	case "vertex":
		if privateKey := config.GetString("private_key"); privateKey != "" {
			config["private_key"], _ = Decrypt(privateKey, encryptionKey)
		}
	}

	return config
}
