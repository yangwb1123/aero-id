package service

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"testing"
)

func TestExportArtifactRoundTrip(t *testing.T) {
	key := deriveExportKey("test-secret")
	plain := []byte(`{"account_id":"a","datasets":[]}`)
	ciphertext, err := encryptExport(plain, key)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(ciphertext, plain) {
		t.Fatal("export was not encrypted")
	}
	decoded, err := decryptExport(ciphertext, key)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, plain) {
		t.Fatalf("round trip = %q, want %q", decoded, plain)
	}
	if _, err := decryptExport(ciphertext, deriveExportKey("wrong-secret")); err == nil {
		t.Fatal("artifact decrypted with the wrong key")
	}
}

func TestExportArtifactRejectsInvalidPrefix(t *testing.T) {
	if _, err := decryptExport([]byte("plain"), deriveExportKey("test-secret")); err == nil {
		t.Fatal("invalid artifact was accepted")
	}
}

func TestExportArtifactOpensLegacyV1InOwnedCiphertextBuffer(t *testing.T) {
	key := deriveExportKey("test-secret")
	plain := []byte(`{"account_id":"legacy","schema_version":1}`)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := bytes.Repeat([]byte{0x3d}, gcm.NonceSize())
	prefix := []byte("AERO-ID-EXPORT-V1\x00")
	body := gcm.Seal(nil, nonce, plain, nil)
	artifact := append(append(prefix, nonce...), body...)
	modified := bytes.Clone(artifact)
	modified[len(modified)-1] ^= 1
	if result, err := decryptOwnedExport(modified, key); err == nil || result != nil {
		t.Fatalf("modified artifact disclosed %d bytes, error=%v", len(result), err)
	}
	decoded, err := decryptOwnedExport(artifact, key)
	if err != nil || !bytes.Equal(decoded, plain) {
		t.Fatalf("legacy artifact = %q, error=%v", decoded, err)
	}
	if &decoded[0] != &artifact[len(prefix)+len(nonce)] {
		t.Fatal("the owned ciphertext buffer was not reused")
	}
}
