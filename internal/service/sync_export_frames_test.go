package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"testing"
)

const (
	framePlainBytes   = 64 << 10
	frameTagBytes     = 16
	frameHeaderBytes  = 58
	frameVersionMagic = "AERO-ID-EXPORT-V2\x00"
)

func TestExportFramesGolden(t *testing.T) {
	// Independent Python cryptography HKDF+AESGCM vectors. The two salts
	// authenticate the same plaintext with different derived artifact keys.
	vectors := []string{
		"4145524f2d49442d4558504f52542d563200000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f0000000000000003893465999007fc43b283c68a3006c28785538d50f195d504fca887dc06222a3c39fbaf",
		"4145524f2d49442d4558504f52542d563200fffefdfcfbfaf9f8f7f6f5f4f3f2f1f0efeeedecebeae9e8e7e6e5e4e3e2e1e00000000000000003d057fdb581db43884509c93faeca88e77d3b079933a5ad787e5cf4c000404d7fa95dbe",
	}
	for _, encoded := range vectors {
		data, err := hex.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		size, err := decodeExportFrames(t.Context(), &out, bytes.NewReader(data), exportFrameTestKey(), 3)
		if err != nil || size != 3 || out.String() != "abc" {
			t.Fatalf("golden decode = %q, %d, %v", out.String(), size, err)
		}
	}
}

func TestExportFramesRoundTripAndReadBounds(t *testing.T) {
	for _, size := range []int{0, 1, framePlainBytes - 1, framePlainBytes, framePlainBytes + 1, 2 * framePlainBytes} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			plain := bytes.Repeat([]byte{0xc2}, size)
			var encoded, decoded bytes.Buffer
			source := &fragmentedExportFrameReader{reader: bytes.NewReader(plain)}
			if err := encodeExportFrames(t.Context(), &encoded, source, exportFrameTestKey(), int64(size)); err != nil {
				t.Fatal(err)
			}
			wantSize := frameHeaderBytes + size + frameTagBytes*(1+(size+framePlainBytes-1)/framePlainBytes)
			calculated, err := exportFramesEncodedSize(int64(size))
			if err != nil || calculated != int64(wantSize) || encoded.Len() != wantSize || source.maxRead > framePlainBytes {
				t.Fatalf("encoded size %d, calculated %d/%v, wanted %d, max source read %d", encoded.Len(), calculated, err, wantSize, source.maxRead)
			}
			wire := encoded.Bytes()
			declared := binary.BigEndian.Uint64(wire[50:58])
			if string(wire[:len(frameVersionMagic)]) != frameVersionMagic || declared > 2*framePlainBytes || int(declared) != size {
				t.Fatal("wire header magic or declared length differs")
			}
			input := &fragmentedExportFrameReader{reader: bytes.NewReader(wire)}
			got, err := decodeExportFrames(t.Context(), &decoded, input, exportFrameTestKey(), int64(size))
			if err != nil || got != int64(size) || !bytes.Equal(decoded.Bytes(), plain) || input.maxRead > framePlainBytes+frameTagBytes {
				t.Fatalf("decoded size %d, got %d bytes, max coded read %d, error %v", got, decoded.Len(), input.maxRead, err)
			}
		})
	}
}

func TestExportFramesRejectsReorderTamperTruncationAndTrailingBytes(t *testing.T) {
	plain := bytes.Repeat([]byte{0x35}, 2*framePlainBytes)
	artifact := encodedExportFrameTest(t, plain)
	other := encodedExportFrameTest(t, plain)
	if bytes.Equal(artifact[18:50], other[18:50]) || bytes.Equal(artifact[58:], other[58:]) {
		t.Fatal("independent artifacts reused salt or ciphertext")
	}
	const frameBytes = framePlainBytes + frameTagBytes
	for _, tc := range []struct {
		name   string
		change func([]byte) []byte
	}{
		{"short header", func(data []byte) []byte { return data[:frameHeaderBytes-1] }},
		{"magic", func(data []byte) []byte { data[0] ^= 1; return data }},
		{"salt", func(data []byte) []byte { data[18] ^= 1; return data }},
		{"declared size", func(data []byte) []byte { data[57] ^= 1; return data }},
		{"first data frame tag", func(data []byte) []byte { data[frameHeaderBytes+frameBytes-1] ^= 1; return data }},
		{"short data frame", func(data []byte) []byte { return data[:frameHeaderBytes+frameBytes-1] }},
		{"duplicate first frame", func(data []byte) []byte {
			copy(data[frameHeaderBytes+frameBytes:], data[frameHeaderBytes:frameHeaderBytes+frameBytes])
			return data
		}},
		{"reordered frames", func(data []byte) []byte {
			last := bytes.Clone(data[frameHeaderBytes+frameBytes : frameHeaderBytes+2*frameBytes])
			copy(data[frameHeaderBytes+frameBytes:], data[frameHeaderBytes:frameHeaderBytes+frameBytes])
			copy(data[frameHeaderBytes:], last)
			return data
		}},
		{"frame from another artifact", func(data []byte) []byte {
			copy(data[frameHeaderBytes:frameHeaderBytes+frameBytes], other[frameHeaderBytes:frameHeaderBytes+frameBytes])
			return data
		}},
		{"missing terminal", func(data []byte) []byte { return data[:len(data)-frameTagBytes] }},
		{"short terminal", func(data []byte) []byte { return data[:len(data)-1] }},
		{"terminal tag", func(data []byte) []byte { data[len(data)-1] ^= 1; return data }},
		{"trailing byte", func(data []byte) []byte { return append(data, 0) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := tc.change(bytes.Clone(artifact))
			size, err := decodeExportFrames(t.Context(), io.Discard, bytes.NewReader(wire), exportFrameTestKey(), math.MaxInt64)
			if err == nil || size != 0 {
				t.Fatalf("invalid artifact accepted: size %d, error %v", size, err)
			}
		})
	}
	var decoded bytes.Buffer
	if size, err := decodeExportFrames(t.Context(), &decoded, bytes.NewReader(artifact), make([]byte, 32), math.MaxInt64); err == nil || size != 0 || decoded.Len() != 0 {
		t.Fatalf("wrong key released plaintext or authenticated payload: %d/%v/%d", size, err, decoded.Len())
	}
}

func TestExportFramesTrustsOnlyExactCompleteInput(t *testing.T) {
	for _, size := range []int64{-1, 1<<30 + 1, math.MaxInt64} {
		if _, err := exportFramesEncodedSize(size); err == nil {
			t.Fatalf("out of bound plaintext size %d accepted", size)
		}
	}
	if size, err := exportFramesEncodedSize(1 << 30); err != nil || size != (1<<30)+58+16*(1+16384) {
		t.Fatalf("maximum encoded size = %d/%v", size, err)
	}
	for _, size := range []int64{2, 4} {
		if err := encodeExportFrames(t.Context(), io.Discard, bytes.NewBufferString("abc"), exportFrameTestKey(), size); err == nil {
			t.Fatalf("encoder accepted actual length 3 for declared length %d", size)
		}
	}
	data := encodedExportFrameTest(t, []byte("abc"))
	input := bytes.NewReader(data)
	if _, err := decodeExportFrames(t.Context(), io.Discard, input, exportFrameTestKey(), 2); err == nil || input.Len() != len(data)-frameHeaderBytes {
		t.Fatalf("caller limit not enforced before data read: %v, remaining %d", err, input.Len())
	}
	forged := bytes.Clone(data)
	binary.BigEndian.PutUint64(forged[50:58], math.MaxUint64)
	input = bytes.NewReader(forged)
	if _, err := decodeExportFrames(t.Context(), io.Discard, input, exportFrameTestKey(), math.MaxInt64); err == nil || input.Len() != len(forged)-frameHeaderBytes {
		t.Fatalf("hard limit not enforced before data read: %v, remaining %d", err, input.Len())
	}
	empty := encodedExportFrameTest(t, nil)
	if size, err := decodeExportFrames(t.Context(), io.Discard, bytes.NewReader(empty[:frameHeaderBytes]), exportFrameTestKey(), 0); err == nil || size != 0 {
		t.Fatal("empty artifact accepted without an authenticated terminal")
	}
}

func TestExportFramesHandlesCancellationAndArbitraryIOErrors(t *testing.T) {
	key := exportFrameTestKey()
	artifact := encodedExportFrameTest(t, []byte("abc"))
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	input := exportFrameReaderFunc(func(p []byte) (int, error) { cancel(); return copy(p, artifact), nil })
	if _, err := decodeExportFrames(ctx, &out, input, key, 3); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatalf("decode after cancellation = %v, wrote %d bytes", err, out.Len())
	}
	if err := encodeExportFrames(ctx, &out, bytes.NewReader(nil), key, 0); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatalf("encode after cancellation = %v, wrote %d bytes", err, out.Len())
	}
	stalled := exportFrameReaderFunc(func([]byte) (int, error) { return 0, nil })
	if _, err := decodeExportFrames(t.Context(), io.Discard, stalled, key, 3); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("decoder accepted stalled reader: %v", err)
	}
	if err := encodeExportFrames(t.Context(), io.Discard, stalled, key, 0); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("encoder accepted stalled EOF reader: %v", err)
	}
	sink := exportFrameWriterFunc(func(p []byte) (int, error) { return len(p) - 1, nil })
	if _, err := decodeExportFrames(t.Context(), sink, bytes.NewReader(artifact), key, 3); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("decoder swallowed short write: %v", err)
	}
	if err := encodeExportFrames(t.Context(), sink, bytes.NewReader(nil), key, 0); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("encoder swallowed short write: %v", err)
	}
	readFailure := errors.New("synthetic read failure")
	lyingInput := exportFrameReaderFunc(func(p []byte) (int, error) { return copy(p, artifact), readFailure })
	if _, err := decodeExportFrames(t.Context(), io.Discard, lyingInput, key, 3); !errors.Is(err, readFailure) {
		t.Fatalf("decoder swallowed error returned with requested bytes: %v", err)
	}
	reader := bytes.NewReader(artifact)
	failedEOF := exportFrameReaderFunc(func(p []byte) (int, error) {
		if reader.Len() == 0 {
			return 0, errors.Join(io.EOF, readFailure)
		}
		return reader.Read(p)
	})
	if _, err := decodeExportFrames(t.Context(), io.Discard, failedEOF, key, 3); !errors.Is(err, readFailure) {
		t.Fatalf("decoder accepted a wrapped end-of-stream failure: %v", err)
	}
}

func exportFrameTestKey() []byte { return bytes.Repeat([]byte{0xab}, 32) }

func encodedExportFrameTest(t *testing.T, plain []byte) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := encodeExportFrames(t.Context(), &encoded, bytes.NewReader(plain), exportFrameTestKey(), int64(len(plain))); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

type exportFrameReaderFunc func([]byte) (int, error)

func (f exportFrameReaderFunc) Read(p []byte) (int, error) { return f(p) }

type exportFrameWriterFunc func([]byte) (int, error)

func (f exportFrameWriterFunc) Write(p []byte) (int, error) { return f(p) }

type fragmentedExportFrameReader struct {
	reader  *bytes.Reader
	maxRead int
}

func (r *fragmentedExportFrameReader) Read(p []byte) (int, error) {
	r.maxRead = max(r.maxRead, len(p))
	n, err := r.reader.Read(p[:min(251, len(p))])
	if r.reader.Len() == 0 {
		return n, io.EOF
	}
	return n, err
}
