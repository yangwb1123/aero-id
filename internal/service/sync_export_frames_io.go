package service

import (
	"context"
	"io"
)

// exportFrameInput remembers EOF returned with data and checks cancellation on
// both sides of each bounded read. The reader owns cancellation of blocked IO.
type exportFrameInput struct {
	ctx context.Context
	src io.Reader
	eof bool
}

func (r *exportFrameInput) read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.eof {
		return 0, nil
	}
	n, err := r.src.Read(data)
	if ctxErr := r.ctx.Err(); ctxErr != nil {
		return 0, ctxErr
	}
	if n < 0 || n > len(data) {
		return 0, errInvalidExportFrames
	}
	if n == 0 && err == nil {
		return 0, io.ErrNoProgress
	}
	// io.Reader requires the EOF sentinel itself. An error that also wraps
	// EOF does not establish the artifact's complete termination.
	r.eof = err == io.EOF
	if r.eof {
		return n, nil
	}
	return n, err
}

func (r *exportFrameInput) readExact(data []byte) error {
	for len(data) > 0 {
		n, err := r.read(data)
		if err != nil {
			return err
		}
		data = data[n:]
		if r.eof && len(data) > 0 {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}

func (r *exportFrameInput) requireEOF() error {
	var extra [1]byte
	n, err := r.read(extra[:])
	if err != nil {
		return err
	}
	if n != 0 || !r.eof {
		return errInvalidExportFrames
	}
	return nil
}

func writeExportFrame(ctx context.Context, dst io.Writer, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	n, err := dst.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return ctx.Err()
}
