package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

const exportArtifactV1Prefix = "AERO-ID-EXPORT-V1\x00"

var errInvalidExportArtifact = errors.New("invalid export artifact")

func deriveExportKey(value string) []byte {
	if value == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}

func exportArtifactCipher(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func encryptExport(data, key []byte) ([]byte, error) {
	gcm, err := exportArtifactCipher(key)
	if err != nil {
		return nil, err
	}
	headerSize := len(exportArtifactV1Prefix) + gcm.NonceSize()
	encrypted := make([]byte, headerSize, headerSize+len(data)+gcm.Overhead())
	copy(encrypted, exportArtifactV1Prefix)
	nonce := encrypted[len(exportArtifactV1Prefix):]
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(encrypted, nonce, data, nil), nil
}

func decryptExport(data, key []byte) ([]byte, error) {
	return openExportArtifact(data, key, false)
}

// decryptOwnedExport reuses the buffer read from storage. The caller must
// discard ciphertext contents on return, including after a failed check.
func decryptOwnedExport(data, key []byte) ([]byte, error) {
	return openExportArtifact(data, key, true)
}

func openExportArtifact(data, key []byte, owned bool) ([]byte, error) {
	prefixSize := len(exportArtifactV1Prefix)
	if len(data) <= prefixSize || string(data[:prefixSize]) != exportArtifactV1Prefix {
		return nil, errInvalidExportArtifact
	}
	gcm, err := exportArtifactCipher(key)
	if err != nil {
		return nil, err
	}
	headerSize := prefixSize + gcm.NonceSize()
	if len(data) < headerSize+gcm.Overhead() {
		return nil, errInvalidExportArtifact
	}
	nonce, ciphertext := data[prefixSize:headerSize], data[headerSize:]
	var plain []byte
	if owned {
		plain = ciphertext[:0]
	}
	return gcm.Open(plain, nonce, ciphertext, nil)
}
