package adapter

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"

	"github.com/influento/tmux-plugins/tmux-agent/internal/agent/spec"
)

// FirstAnswerTail is how much of a transcript's end TailAnswers reads first,
// then WideAnswerTail when that holds no more answers than asked for, and the
// whole transcript last: a turn's end reads it under tmux-agent's lock.
const (
	FirstAnswerTail = 256 << 10
	WideAnswerTail  = 8 << 20
)

// TailLines returns the whole lines in the last n bytes of transcript; nil
// when it cannot be read.
func TailLines(transcript string, n int64) [][]byte {
	if transcript == "" {
		return nil
	}
	f, err := os.Open(transcript)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	return ReadTailLines(f, st.Size(), n)
}

// ReadTailLines reads the whole lines in the last n bytes of r of length size.
func ReadTailLines(r io.ReaderAt, size, n int64) [][]byte {
	off := max(0, size-n)
	buf := make([]byte, size-off)
	got, err := r.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	buf = buf[:got]
	if off > 0 { // the first line is cut
		_, buf, _ = bytes.Cut(buf, []byte("\n"))
	}
	return bytes.Split(buf, []byte("\n"))
}

// LastLineEnd finds the offset just past the file's last newline at or after
// from; from when there is none.
func LastLineEnd(f *os.File, from int64) (int64, error) {
	fi, err := f.Stat()
	if err != nil {
		return from, err
	}
	const block = 64 << 10
	buf := make([]byte, block)
	for end := fi.Size(); end > from; {
		start := max(end-block, from)
		n, err := f.ReadAt(buf[:end-start], start)
		if err != nil && !errors.Is(err, io.EOF) {
			return from, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return start + int64(i) + 1, nil
		}
		end = start
	}
	return from, nil
}

// TailAnswers reads the last n answers from transcript by widening the tail
// window until read returns n+1 answers (dropping the oldest, which may be
// cut by the tail boundary), falling back to reading the whole file.
func TailAnswers(transcript string, n int, read func(*bufio.Reader, int) []spec.Answer) []spec.Answer {
	if transcript == "" || n < 1 {
		return nil
	}
	f, err := os.Open(transcript)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	for _, tail := range []int64{FirstAnswerTail, WideAnswerTail} {
		off := st.Size() - tail
		if off <= 0 {
			break
		}
		r := bufio.NewReader(io.NewSectionReader(f, off, tail))
		spec.DiscardLine(r) // the first line is cut
		if as := read(r, n+1); len(as) == n+1 {
			return as[1:]
		}
	}
	return read(bufio.NewReader(io.NewSectionReader(f, 0, st.Size())), n)
}
