package usagestats

import (
	"bufio"
	"bytes"
	"io"
	"os"
)

// tailFingerprintLen is how many bytes just before the read offset are kept to
// notice a file that was rewritten in place.
const tailFingerprintLen = 64

// tailPos is the resume point of a JSONL file that is only ever appended to:
// the byte offset after the last complete line consumed, plus enough identity
// to tell that the bytes before it are still the ones that were parsed.
type tailPos struct {
	info   os.FileInfo
	offset int64
	tail   []byte // up to tailFingerprintLen bytes ending at offset
	// lastRead is how many bytes the latest readLines call consumed.
	lastRead int64
}

// resumable reports whether f is provably the file this position was taken
// from, grown since: the same file (device and inode), not shorter than the
// offset, and with the bytes right before the offset unchanged.
func (p *tailPos) resumable(f *os.File) bool {
	if p.info == nil {
		return p.offset == 0
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(p.info, info) || info.Size() < p.offset {
		return false
	}
	if len(p.tail) == 0 {
		return true
	}
	buf := make([]byte, len(p.tail))
	if _, err := f.ReadAt(buf, p.offset-int64(len(buf))); err != nil {
		return false
	}
	return bytes.Equal(buf, p.tail)
}

// readLines feeds every complete line from the offset to the current end of
// file to fn and advances the offset past them. A trailing line without a
// newline is still being written and is left for the next call. fn must not
// keep the slice. After an error the position is not meaningful.
func (p *tailPos) readLines(f *os.File, fn func(line []byte)) error {
	if info, err := f.Stat(); err == nil {
		p.info = info
	}
	start := p.offset
	defer func() { p.lastRead = p.offset - start }()
	if _, err := f.Seek(p.offset, io.SeekStart); err != nil {
		return err
	}
	rd := bufio.NewReaderSize(f, 64*1024)
	for {
		line, readErr := rd.ReadBytes('\n')
		if len(line) > 0 {
			if line[len(line)-1] != '\n' && readErr == io.EOF {
				return nil
			}
			p.offset += int64(len(line))
			p.noteTail(line)
			fn(line)
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func (p *tailPos) noteTail(line []byte) {
	if len(line) >= tailFingerprintLen {
		p.tail = append(p.tail[:0], line[len(line)-tailFingerprintLen:]...)
		return
	}
	p.tail = append(p.tail, line...)
	if extra := len(p.tail) - tailFingerprintLen; extra > 0 {
		p.tail = p.tail[:copy(p.tail, p.tail[extra:])]
	}
}
