package service

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"sync"
	"testing"
	"time"
)

func TestExportSpoolIsAnonymousAndReadsSameDescriptor(t *testing.T) {
	dir := t.TempDir()
	pool := newExportSpoolTestPool(t, dir, 6, 1)
	spool := openExportSpoolTest(t, pool, 6)
	path := spool.file.Name()
	info, err := spool.file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("private spool stat = %v/%v", info, err)
	}
	assertEmptySpoolDirectory(t, dir)
	if n, err := spool.Write([]byte{0, 1, 2}); n != 3 || err != nil {
		t.Fatalf("first write = %d/%v", n, err)
	}
	if n, err := spool.Write([]byte{3, 4, 5}); n != 3 || err != nil {
		t.Fatalf("exact remaining write = %d/%v", n, err)
	}
	assertEmptySpoolDirectory(t, dir)
	// Creating a different file under the old name must neither replace the
	// spool's contents nor cause Close to remove the replacement.
	shadow := []byte("other contents")
	if err := os.WriteFile(path, shadow, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := spool.Rewind(); err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(spool)
		if err != nil || !bytes.Equal(data, []byte{0, 1, 2, 3, 4, 5}) {
			t.Fatalf("rewound bytes = %v/%v", data, err)
		}
	}
	if err := spool.Close(); err != nil {
		t.Fatal(err)
	}
	if err := spool.Close(); err != nil {
		t.Fatalf("repeated close = %v", err)
	}
	if current, err := os.ReadFile(path); err != nil || !bytes.Equal(current, shadow) {
		t.Fatalf("replacement = %q/%v", current, err)
	}
	openExportSpoolTest(t, pool, 6)
}

func TestExportSpoolEnforcesBothReservationLimits(t *testing.T) {
	pool := newExportSpoolTestPool(t, t.TempDir(), math.MaxInt64, 2)
	first := openExportSpoolTest(t, pool, math.MaxInt64-1)
	if spool, err := pool.Open(2); spool != nil || !errors.Is(err, errExportSpoolCapacity) {
		t.Fatalf("reservation above remaining bytes = %v/%v", spool, err)
	}
	second := openExportSpoolTest(t, pool, 1)
	if spool, err := pool.Open(0); spool != nil || !errors.Is(err, errExportSpoolCapacity) {
		t.Fatalf("zero-size reservation bypassed descriptor cap: %v/%v", spool, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	openExportSpoolTest(t, pool, math.MaxInt64)
	if spool, err := pool.Open(-1); spool != nil || !errors.Is(err, errExportSpoolSize) {
		t.Fatalf("negative reservation = %v/%v", spool, err)
	}
}

func TestExportSpoolCountsEmptyFilesWithoutReservingBytes(t *testing.T) {
	pool := newExportSpoolTestPool(t, t.TempDir(), 0, 1)
	spool := openExportSpoolTest(t, pool, 0)
	if second, err := pool.Open(0); second != nil || !errors.Is(err, errExportSpoolCapacity) {
		t.Fatalf("second empty descriptor = %v/%v", second, err)
	}
	if err := spool.Close(); err != nil {
		t.Fatal(err)
	}
	openExportSpoolTest(t, pool, 0)
}

func TestExportSpoolRejectsOversizeBeforeWritingAndReleasesBudget(t *testing.T) {
	pool := newExportSpoolTestPool(t, t.TempDir(), 3, 1)
	spool := openExportSpoolTest(t, pool, 3)
	file := &testExportSpoolFile{exportSpoolFile: spool.file}
	spool.file = file
	if n, err := spool.Write([]byte("ab")); n != 2 || err != nil {
		t.Fatalf("initial write = %d/%v", n, err)
	}
	if n, err := spool.Write([]byte("cd")); n != 0 || !errors.Is(err, errExportSpoolSize) {
		t.Fatalf("oversize write = %d/%v", n, err)
	}
	if file.writes != 1 || file.closes != 1 {
		t.Fatalf("oversize touched file or leaked descriptor: %d writes, %d closes", file.writes, file.closes)
	}
	if _, err := spool.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("failed spool is still readable: %v", err)
	}
	openExportSpoolTest(t, pool, 3)
}

func TestExportSpoolReleasesBudgetAfterOpenAndUnlinkErrors(t *testing.T) {
	dir := t.TempDir()
	pool := newExportSpoolTestPool(t, dir, 3, 1)
	synthetic := errors.New("synthetic filesystem failure")
	create := pool.createFile
	pool.createFile = func() (exportSpoolFile, error) { return nil, synthetic }
	if spool, err := pool.Open(3); spool != nil || !errors.Is(err, synthetic) {
		t.Fatalf("failed create = %v/%v", spool, err)
	}
	pool.createFile = create
	pool.unlinkFile = func(string) error { return synthetic }
	if spool, err := pool.Open(3); spool != nil || !errors.Is(err, synthetic) {
		t.Fatalf("failed unlink = %v/%v", spool, err)
	}
	assertEmptySpoolDirectory(t, dir)
	pool.unlinkFile = os.Remove
	openExportSpoolTest(t, pool, 3)
}

func TestExportSpoolRejectsDescriptorWithAnotherLink(t *testing.T) {
	dir := t.TempDir()
	pool := newExportSpoolTestPool(t, dir, 3, 1)
	var secondLink string
	pool.unlinkFile = func(path string) error {
		secondLink = path + ".link"
		if err := os.Link(path, secondLink); err != nil {
			return err
		}
		return os.Remove(path)
	}
	if spool, err := pool.Open(3); spool != nil || !errors.Is(err, errExportSpoolNotAnonymous) {
		t.Fatalf("linked descriptor admitted: %v/%v", spool, err)
	}
	info, err := os.Stat(secondLink)
	if err != nil || info.Size() != 0 {
		t.Fatalf("alternate link received bytes: %v/%v", info, err)
	}
	pool.unlinkFile = os.Remove
	openExportSpoolTest(t, pool, 3)
}

func TestExportSpoolFailsClosedOnShortWriteAndInvalidReadTransitions(t *testing.T) {
	pool := newExportSpoolTestPool(t, t.TempDir(), 3, 1)
	spool := openExportSpoolTest(t, pool, 3)
	file := &testExportSpoolFile{exportSpoolFile: spool.file, shortWrite: true}
	spool.file = file
	if n, err := spool.Write([]byte("abc")); n != 2 || !errors.Is(err, io.ErrShortWrite) || file.closes != 1 {
		t.Fatalf("short write = %d/%v, close count %d", n, err, file.closes)
	}
	spool = openExportSpoolTest(t, pool, 3)
	if _, err := spool.Read(make([]byte, 1)); !errors.Is(err, errExportSpoolState) {
		t.Fatalf("read before rewind = %v", err)
	}
	spool = openExportSpoolTest(t, pool, 3)
	if err := spool.Rewind(); err != nil {
		t.Fatal(err)
	}
	if _, err := spool.Write([]byte("abc")); !errors.Is(err, errExportSpoolState) {
		t.Fatalf("write after rewind = %v", err)
	}
	openExportSpoolTest(t, pool, 3)
}

func TestExportSpoolReleasesBudgetAfterDescriptorErrors(t *testing.T) {
	pool := newExportSpoolTestPool(t, t.TempDir(), 3, 1)
	synthetic := errors.New("synthetic descriptor failure")
	for _, operation := range []string{"seek", "read", "close"} {
		t.Run(operation, func(t *testing.T) {
			spool := openExportSpoolTest(t, pool, 3)
			file := &testExportSpoolFile{exportSpoolFile: spool.file}
			spool.file = file
			var err error
			switch operation {
			case "seek":
				file.seekErr = synthetic
				err = spool.Rewind()
			case "read":
				if err := spool.Rewind(); err != nil {
					t.Fatal(err)
				}
				file.readErr = synthetic
				_, err = spool.Read(make([]byte, 1))
			case "close":
				file.closeErr = synthetic
				err = spool.Close()
			}
			if !errors.Is(err, synthetic) || file.closes != 1 {
				t.Fatalf("%s = %v, close count %d", operation, err, file.closes)
			}
			if err := spool.Close(); err != nil || file.closes != 1 {
				t.Fatalf("repeated close = %v, close count %d", err, file.closes)
			}
			openExportSpoolTest(t, pool, 3)
		})
	}
}

func TestExportSpoolConcurrentReservationsAndCloses(t *testing.T) {
	dir := t.TempDir()
	pool := newExportSpoolTestPool(t, dir, 9, 5)
	const contenders = 24
	type openResult struct {
		spool *exportCiphertextSpool
		err   error
	}
	start := make(chan struct{})
	results := make(chan openResult, contenders)
	for range contenders {
		go func() {
			<-start
			spool, err := pool.Open(3)
			results <- openResult{spool, err}
		}()
	}
	close(start)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	var active []*exportCiphertextSpool
	for range contenders {
		select {
		case result := <-results:
			if result.err == nil {
				active = append(active, result.spool)
				t.Cleanup(func() { _ = result.spool.Close() })
			} else if !errors.Is(result.err, errExportSpoolCapacity) {
				t.Fatalf("unexpected open failure: %v", result.err)
			}
		case <-deadline.C:
			t.Fatal("spool reservations blocked waiting for capacity")
		}
	}
	if len(active) != 3 {
		t.Fatalf("active reservations = %d, want 3", len(active))
	}
	assertEmptySpoolDirectory(t, dir)
	var closed sync.WaitGroup
	for _, spool := range active {
		for range 2 {
			closed.Go(func() {
				if err := spool.Close(); err != nil {
					t.Error(err)
				}
			})
		}
	}
	closed.Wait()
	openExportSpoolTest(t, pool, 9)
}

type testExportSpoolFile struct {
	exportSpoolFile
	shortWrite                 bool
	writes, closes             int
	seekErr, readErr, closeErr error
}

func (f *testExportSpoolFile) Write(data []byte) (int, error) {
	f.writes++
	if f.shortWrite {
		return len(data) - 1, nil
	}
	return f.exportSpoolFile.Write(data)
}

func (f *testExportSpoolFile) Seek(offset int64, whence int) (int64, error) {
	if f.seekErr != nil {
		return 0, f.seekErr
	}
	return f.exportSpoolFile.Seek(offset, whence)
}

func (f *testExportSpoolFile) Read(data []byte) (int, error) {
	if f.readErr != nil {
		return 0, f.readErr
	}
	return f.exportSpoolFile.Read(data)
}

func (f *testExportSpoolFile) Close() error {
	f.closes++
	return errors.Join(f.exportSpoolFile.Close(), f.closeErr)
}

func newExportSpoolTestPool(t *testing.T, dir string, capacity int64, files int) *exportSpoolPool {
	t.Helper()
	pool, err := newExportSpoolPool(dir, capacity, files)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func openExportSpoolTest(t *testing.T, pool *exportSpoolPool, size int64) *exportCiphertextSpool {
	t.Helper()
	spool, err := pool.Open(size)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = spool.Close() })
	return spool
}

func assertEmptySpoolDirectory(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("spool left named files: %v/%v", entries, err)
	}
}
