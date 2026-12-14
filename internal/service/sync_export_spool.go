package service

import (
	"errors"
	"io"
	"os"
	"sync"
	"syscall"
)

var (
	errExportSpoolCapacity     = errors.New("export spool capacity is unavailable")
	errExportSpoolSize         = errors.New("export spool size is out of bounds")
	errExportSpoolState        = errors.New("export spool is not in the requested mode")
	errExportSpoolNotAnonymous = errors.New("export spool file is not private and anonymous")
)

type exportSpoolFile interface {
	io.ReadWriteSeeker
	io.Closer
	Name() string
	Stat() (os.FileInfo, error)
}

// exportSpoolPool reserves bytes and open descriptors before any file IO.
// Each pool belongs to one service instance. Reservations never wait for space.
type exportSpoolPool struct {
	mu            sync.Mutex
	maxBytes      int64
	maxFiles      int
	reservedBytes int64
	reservedFiles int
	createFile    func() (exportSpoolFile, error)
	unlinkFile    func(string) error
}

func newExportSpoolPool(directory string, maxBytes int64, maxFiles int) (*exportSpoolPool, error) {
	if maxBytes < 0 || maxFiles <= 0 {
		return nil, errExportSpoolCapacity
	}
	return &exportSpoolPool{
		maxBytes:   maxBytes,
		maxFiles:   maxFiles,
		createFile: func() (exportSpoolFile, error) { return os.CreateTemp(directory, ".aero-export-") },
		unlinkFile: os.Remove,
	}, nil
}

// Open returns an unlinked ciphertext staging file with the full maxBytes
// reservation. An empty spool still holds one descriptor reservation.
func (p *exportSpoolPool) Open(maxBytes int64) (*exportCiphertextSpool, error) {
	if err := p.reserve(maxBytes); err != nil {
		return nil, err
	}
	file, err := p.createFile()
	if err != nil {
		p.release(maxBytes)
		return nil, err
	}
	spool := &exportCiphertextSpool{pool: p, maxBytes: maxBytes, file: file}
	path := file.Name()
	if err := p.unlinkFile(path); err != nil {
		// This path has never accepted ciphertext. Close before retrying its
		// removal and check identity in case the original name was replaced.
		info, statErr := file.Stat()
		closeErr := spool.Close()
		return nil, errors.Join(err, statErr, closeErr, removeNamedExportSpool(path, info))
	}
	if err := verifyAnonymousExportSpool(file); err != nil {
		return nil, errors.Join(err, spool.Close())
	}
	return spool, nil
}

func (p *exportSpoolPool) reserve(size int64) error {
	if size < 0 {
		return errExportSpoolSize
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reservedFiles == p.maxFiles || size > p.maxBytes-p.reservedBytes {
		return errExportSpoolCapacity
	}
	p.reservedBytes += size
	p.reservedFiles++
	return nil
}

func (p *exportSpoolPool) release(size int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reservedBytes -= size
	p.reservedFiles--
}

func verifyAnonymousExportSpool(file exportSpoolFile) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 0 || int(stat.Uid) != os.Geteuid() || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() != 0 {
		return errExportSpoolNotAnonymous
	}
	return nil
}

func removeNamedExportSpool(path string, original os.FileInfo) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if original == nil || !os.SameFile(original, info) {
		return errExportSpoolNotAnonymous
	}
	return os.Remove(path)
}

// exportCiphertextSpool appends ciphertext until Rewind. The same descriptor
// then becomes read-only to the caller. Errors close it and release its budget.
type exportCiphertextSpool struct {
	mu       sync.Mutex
	pool     *exportSpoolPool
	file     exportSpoolFile
	maxBytes int64
	written  int64
	reading  bool
}

func (s *exportCiphertextSpool) Write(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return 0, os.ErrClosed
	}
	if s.reading {
		return 0, errors.Join(errExportSpoolState, s.closeLocked())
	}
	if int64(len(data)) > s.maxBytes-s.written {
		return 0, errors.Join(errExportSpoolSize, s.closeLocked())
	}
	n, err := s.file.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return n, errors.Join(err, s.closeLocked())
	}
	s.written += int64(n)
	return n, nil
}

func (s *exportCiphertextSpool) Rewind() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return os.ErrClosed
	}
	offset, err := s.file.Seek(0, io.SeekStart)
	if err != nil {
		return errors.Join(err, s.closeLocked())
	}
	if offset != 0 {
		return errors.Join(errExportSpoolState, s.closeLocked())
	}
	s.reading = true
	return nil
}

func (s *exportCiphertextSpool) Read(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return 0, os.ErrClosed
	}
	if !s.reading {
		return 0, errors.Join(errExportSpoolState, s.closeLocked())
	}
	n, err := s.file.Read(data)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, errors.Join(err, s.closeLocked())
	}
	return n, err
}

func (s *exportCiphertextSpool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeLocked()
}

func (s *exportCiphertextSpool) closeLocked() error {
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	s.pool.release(s.maxBytes)
	return err
}
