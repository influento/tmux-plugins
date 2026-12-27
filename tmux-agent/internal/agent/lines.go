package agent

import (
	"bufio"
	"errors"
	"io"
)

// MaxLine is the longest transcript line read; longer ones (such as a
// base64-bearing tool payload or a request with a whole file in it) are
// skipped whole.
const MaxLine = 16 << 20

// EachLine calls fn with each line of r up to MaxLine bytes; longer lines
// are skipped whole.
func EachLine(r *bufio.Reader, fn func(line []byte)) error {
	return EachLineUntil(r, func(line []byte) bool {
		fn(line)
		return true
	})
}

// EachLineUntil calls fn with each line of r up to MaxLine bytes until fn
// returns false or r ends; longer lines are skipped whole.
func EachLineUntil(r *bufio.Reader, fn func(line []byte) bool) error {
	var long []byte
	skipping := false
	for {
		chunk, err := r.ReadSlice('\n')
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			if !skipping {
				if len(long)+len(chunk) > MaxLine {
					long, skipping = nil, true
				} else {
					long = append(long, chunk...)
				}
			}
			continue
		case skipping:
			skipping = false
		case len(long) > 0:
			if len(long)+len(chunk) <= MaxLine && !fn(append(long, chunk...)) {
				return nil
			}
			long = long[:0]
		case len(chunk) > 0:
			if len(chunk) <= MaxLine && !fn(chunk) {
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// DiscardLine advances r past the next newline without buffering the line.
func DiscardLine(r *bufio.Reader) {
	for {
		_, err := r.ReadSlice('\n')
		if !errors.Is(err, bufio.ErrBufferFull) {
			return
		}
	}
}
