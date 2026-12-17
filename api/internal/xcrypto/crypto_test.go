package xcrypto

import (
	"strings"
	"testing"
)

func TestDecryptRejectsWrongKeyAfterEncrypt(t *testing.T) {
	plaintext := "secret"
	correctKey := strings.Repeat("a", 32)
	wrongKey := strings.Repeat("b", 32)

	encrypted, err := Encrypt(plaintext, correctKey)
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}

	decrypted, err := Decrypt(encrypted, correctKey)
	if err != nil {
		t.Fatalf("Decrypt() with correct key error = %v", err)
	}
	if decrypted != plaintext {
		t.Fatalf("Decrypt() = %q, want %q", decrypted, plaintext)
	}

	if decrypted, err := Decrypt(encrypted, wrongKey); err == nil {
		t.Fatalf("Decrypt() with wrong key = %q, want error", decrypted)
	}
}
