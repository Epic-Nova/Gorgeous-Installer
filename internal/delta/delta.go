// Package delta builds and verifies single-hop binary patches over exact ZIP
// bytes. GTD1 stores a big-endian header followed by COPY, DATA and END records.
// It never extracts a file or resolves a path from untrusted patch data.
package delta

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	// MaxFileSize bounds each input and output in the GTD1 protocol.
	MaxFileSize = 2 << 30
	maxRecords  = 1_000_000
	opEnd       = 0
	opCopy      = 1
	opData      = 2
)

type header struct {
	Magic        [4]byte
	Base, Target [sha256.Size]byte
	Size         uint64
}

func openInput(path string) (*os.File, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Size() > MaxFileSize) {
		err = fmt.Errorf("delta input must be a regular file of at most %d bytes", MaxFileSize)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// Keep the previous output intact until writing and verification have succeeded.
// Refuse hard links to the inputs as well as direct path collisions.
func writeResult(path string, base, source os.FileInfo, produce func(*os.File) error) error {
	if existing, err := os.Stat(path); err == nil {
		if !existing.Mode().IsRegular() || os.SameFile(existing, base) || os.SameFile(existing, source) {
			return errors.New("invalid delta output path")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	result, err := os.CreateTemp(filepath.Dir(path), ".delta-*")
	if err != nil {
		return err
	}
	defer os.Remove(result.Name())
	err = produce(result)
	if closeErr := result.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(result.Name(), path)
}

func expectedHeader(baseSHA, targetSHA string, targetSize int64) (header, error) {
	if targetSize < 0 || targetSize > MaxFileSize {
		return header{}, errors.New("invalid delta target size")
	}
	h := header{Magic: [4]byte{'G', 'T', 'D', '1'}, Size: uint64(targetSize)}
	if len(baseSHA) != hex.EncodedLen(sha256.Size) || len(targetSHA) != hex.EncodedLen(sha256.Size) {
		return header{}, errors.New("delta requires two complete SHA-256 digests")
	}
	if _, err := hex.Decode(h.Base[:], []byte(baseSHA)); err != nil {
		return header{}, err
	}
	if _, err := hex.Decode(h.Target[:], []byte(targetSHA)); err != nil {
		return header{}, err
	}
	return h, nil
}

// Apply reconstructs targetPath from a full base and a GTD1 patch. Supply the
// trusted release metadata from the API, never values read from the patch.
func Apply(basePath, patchPath, targetPath, baseSHA, targetSHA string, targetSize int64) error {
	expected, err := expectedHeader(baseSHA, targetSHA, targetSize)
	if err != nil {
		return err
	}
	patch, patchInfo, err := openInput(patchPath)
	if err != nil {
		return err
	}
	defer patch.Close()
	r := bufio.NewReaderSize(io.LimitReader(patch, MaxFileSize+1), 64<<10)
	var actual header
	if err := binary.Read(r, binary.BigEndian, &actual); err != nil {
		return fmt.Errorf("read delta header: %w", err)
	}
	if actual != expected {
		return errors.New("delta header disagrees with release metadata")
	}
	base, baseInfo, err := openInput(basePath)
	if err != nil {
		return err
	}
	defer base.Close()
	digest := sha256.New()
	if _, err = io.Copy(digest, io.LimitReader(base, MaxFileSize+1)); err != nil {
		return err
	}
	if !bytes.Equal(digest.Sum(nil), expected.Base[:]) {
		return errors.New("delta base SHA-256 mismatch")
	}
	return writeResult(targetPath, baseInfo, patchInfo, func(out *os.File) error {
		digest.Reset()
		w := bufio.NewWriterSize(io.MultiWriter(out, digest), 64<<10)
		if err := replay(r, base, baseInfo.Size(), w, targetSize); err != nil {
			return fmt.Errorf("apply delta: %w", err)
		}
		if err := w.Flush(); err != nil {
			return err
		}
		if !bytes.Equal(digest.Sum(nil), expected.Target[:]) {
			return errors.New("delta target SHA-256 mismatch")
		}
		return nil
	})
}

func replay(r *bufio.Reader, base io.ReaderAt, baseSize int64, out io.Writer, remaining int64) error {
	scratch := make([]byte, 64<<10)
	for count := 0; ; count++ {
		op, err := r.ReadByte()
		if err != nil {
			return err
		}
		if op == opEnd {
			if _, err := r.ReadByte(); err != io.EOF || remaining != 0 {
				return errors.New("invalid delta end or target length")
			}
			return nil
		}
		if count >= maxRecords {
			return errors.New("too many delta records")
		}
		var offset uint64
		switch op {
		case opCopy:
			if err := binary.Read(r, binary.BigEndian, &offset); err != nil {
				return err
			}
		case opData:
		default:
			return errors.New("invalid delta opcode")
		}
		var n uint32
		if err := binary.Read(r, binary.BigEndian, &n); err != nil {
			return err
		}
		length := int64(n)
		if length == 0 || length > remaining {
			return errors.New("invalid delta record size")
		}
		var src io.Reader = r
		if op == opCopy {
			if offset > uint64(baseSize) || length > baseSize-int64(offset) {
				return errors.New("delta copy exceeds base")
			}
			src = io.NewSectionReader(base, int64(offset), length)
		}
		copied, err := io.CopyBuffer(out, io.LimitReader(src, length), scratch)
		if err != nil {
			return err
		}
		if copied != length {
			return io.ErrUnexpectedEOF
		}
		remaining -= length
	}
}
