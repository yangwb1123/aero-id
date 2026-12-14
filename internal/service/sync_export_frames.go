package service

import (
	"context"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
)

// V2 stores a magic prefix, a 32-byte salt, and the big-endian plaintext size.
// Each data frame covers up to 64 KiB and adds a 16-byte tag. The final frame
// contains an authenticated empty payload even for an empty artifact.
const (
	exportFramesMagic             = "AERO-ID-EXPORT-V2\x00"
	exportFramesSaltEnd           = len(exportFramesMagic) + 32
	exportFramesHeaderSize        = exportFramesSaltEnd + 8
	exportFramesPlainSize         = 64 << 10
	exportFramesTagSize           = 16
	exportFramesMaxPlainSize      = 1 << 30
	exportFramesKeyInfo           = "aero-id/export/v2/aes-256-gcm/artifact-key"
	exportFrameData          byte = 0
	exportFrameEnd           byte = 1
)

var (
	errInvalidExportFrames = errors.New("invalid export artifact frames")
	errExportFramesSize    = errors.New("export artifact plaintext size is out of bounds")
	errExportFramesKey     = errors.New("export artifact requires a 32-byte key")
)

type exportFramesHeader [exportFramesHeaderSize]byte

func exportFramesEncodedSize(plainSize int64) (int64, error) {
	if plainSize < 0 || plainSize > exportFramesMaxPlainSize {
		return 0, errExportFramesSize
	}
	dataFrames := (plainSize + exportFramesPlainSize - 1) / exportFramesPlainSize
	return int64(exportFramesHeaderSize) + plainSize + exportFramesTagSize*(dataFrames+1), nil
}

// encodeExportFrames reads exactly plainSize bytes using one bounded frame
// buffer. The destination is incomplete and unusable if encoding fails.
func encodeExportFrames(ctx context.Context, dst io.Writer, src io.Reader, key []byte, plainSize int64) error {
	if plainSize < 0 {
		return errExportFramesSize
	}
	size := uint64(plainSize)
	if size > exportFramesMaxPlainSize {
		return errExportFramesSize
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var header exportFramesHeader
	copy(header[:], exportFramesMagic)
	if _, err := rand.Read(header[len(exportFramesMagic):exportFramesSaltEnd]); err != nil {
		return err
	}
	binary.BigEndian.PutUint64(header[exportFramesSaltEnd:], size)
	frames, err := newExportFrameCipher(header, key)
	if err != nil {
		return err
	}
	if err := writeExportFrame(ctx, dst, header[:]); err != nil {
		return err
	}
	input := exportFrameInput{ctx: ctx, src: src}
	return sealExportFramePayload(dst, &input, frames, uint32(size))
}

func sealExportFramePayload(dst io.Writer, input *exportFrameInput, frames *exportFrameCipher, plainSize uint32) error {
	buffer := make([]byte, min(plainSize, exportFramesPlainSize)+exportFramesTagSize)
	defer clear(buffer)
	var ordinal uint64
	for remaining := plainSize; remaining > 0; ordinal++ {
		size := min(remaining, exportFramesPlainSize)
		if err := input.readExact(buffer[:size]); err != nil {
			return err
		}
		frames.bind(exportFrameData, ordinal, size)
		sealed := frames.aead.Seal(buffer[:0], frames.nonce[:], buffer[:size], frames.aad[:])
		if err := writeExportFrame(input.ctx, dst, sealed); err != nil {
			return err
		}
		remaining -= size
	}
	if err := input.requireEOF(); err != nil {
		return err
	}
	frames.bind(exportFrameEnd, ordinal, 0)
	terminal := frames.aead.Seal(buffer[:0], frames.nonce[:], nil, frames.aad[:])
	return writeExportFrame(input.ctx, dst, terminal)
}

// decodeExportFrames writes individually authenticated frames to a private
// destination. The caller must discard that destination on any error and may
// release its contents only after the terminal tag and EOF have been verified.
func decodeExportFrames(ctx context.Context, dst io.Writer, src io.Reader, key []byte, maxPlainSize int64) (int64, error) {
	if maxPlainSize < 0 {
		return 0, errExportFramesSize
	}
	input := exportFrameInput{ctx: ctx, src: src}
	var header exportFramesHeader
	if err := input.readExact(header[:]); err != nil {
		return 0, err
	}
	if string(header[:len(exportFramesMagic)]) != exportFramesMagic {
		return 0, errInvalidExportFrames
	}
	declaredSize := binary.BigEndian.Uint64(header[exportFramesSaltEnd:])
	if declaredSize > exportFramesMaxPlainSize {
		return 0, errExportFramesSize
	}
	plainSize := uint32(declaredSize)
	if int64(plainSize) > maxPlainSize {
		return 0, errExportFramesSize
	}
	frames, err := newExportFrameCipher(header, key)
	if err != nil {
		return 0, err
	}
	if err := openExportFramePayload(dst, &input, frames, plainSize); err != nil {
		return 0, err
	}
	return int64(plainSize), nil
}

func openExportFramePayload(dst io.Writer, input *exportFrameInput, frames *exportFrameCipher, plainSize uint32) error {
	buffer := make([]byte, min(plainSize, exportFramesPlainSize)+exportFramesTagSize)
	defer clear(buffer)
	var ordinal uint64
	for remaining := plainSize; remaining > 0; ordinal++ {
		size := min(remaining, exportFramesPlainSize)
		plain, err := frames.open(input, buffer[:size+exportFramesTagSize], exportFrameData, ordinal, size)
		if err != nil {
			return err
		}
		if err := writeExportFrame(input.ctx, dst, plain); err != nil {
			return err
		}
		remaining -= size
	}
	if _, err := frames.open(input, buffer[:exportFramesTagSize], exportFrameEnd, ordinal, 0); err != nil {
		return err
	}
	return input.requireEOF()
}

type exportFrameCipher struct {
	aead  cipher.AEAD
	nonce [12]byte
	aad   [exportFramesHeaderSize + 1 + 8 + 4]byte
}

func newExportFrameCipher(header exportFramesHeader, rootKey []byte) (*exportFrameCipher, error) {
	if len(rootKey) != sha256.Size {
		return nil, errExportFramesKey
	}
	key, err := hkdf.Key(sha256.New, rootKey, header[len(exportFramesMagic):exportFramesSaltEnd], exportFramesKeyInfo, sha256.Size)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	aead, err := exportArtifactCipher(key)
	if err != nil {
		return nil, err
	}
	frames := &exportFrameCipher{aead: aead}
	copy(frames.aad[:], header[:])
	return frames, nil
}

func (f *exportFrameCipher) bind(kind byte, ordinal uint64, size uint32) {
	// Each artifact has its own derived key. Under that key, the zero
	// prefix and ordinal give every data frame and terminal a unique nonce.
	binary.BigEndian.PutUint64(f.nonce[4:], ordinal)
	suffix := f.aad[exportFramesHeaderSize:]
	suffix[0] = kind
	binary.BigEndian.PutUint64(suffix[1:9], ordinal)
	binary.BigEndian.PutUint32(suffix[9:], size)
}

func (f *exportFrameCipher) open(input *exportFrameInput, encoded []byte, kind byte, ordinal uint64, size uint32) ([]byte, error) {
	if err := input.readExact(encoded); err != nil {
		return nil, err
	}
	f.bind(kind, ordinal, size)
	plain, err := f.aead.Open(encoded[:0], f.nonce[:], encoded, f.aad[:])
	if err != nil {
		return nil, errInvalidExportFrames
	}
	return plain, nil
}
