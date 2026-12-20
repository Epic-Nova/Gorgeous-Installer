package delta

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash/crc64"
	"io"
	"os"
)

// Create writes a GTD1 patch for the exact target bytes. Callers should prefer
// the full ZIP when the patch is too large to justify a separate download.
func Create(basePath, targetPath, patchPath string) error {
	base, baseInfo, err := openInput(basePath)
	if err != nil {
		return err
	}
	defer base.Close()
	target, targetInfo, err := openInput(targetPath)
	if err != nil {
		return err
	}
	defer target.Close()

	// Limit the index to 524288 entries even on files with a boundary at
	// every possible position. Smaller ZIPs get finer-grained matching.
	minChunk := 64
	for max(baseInfo.Size(), targetInfo.Size()) > int64(minChunk)*(1<<19) {
		minChunk *= 2
	}
	index := make(map[[sha256.Size]byte]uint32)
	baseHash, err := scan(base, baseInfo.Size(), minChunk, func(offset uint32, data []byte) error {
		index[sha256.Sum256(data)] = offset
		return nil
	})
	if err != nil {
		return err
	}

	return writeResult(patchPath, baseInfo, targetInfo, func(out *os.File) error {
		h := header{Magic: [4]byte{'G', 'T', 'D', '1'}, Base: baseHash, Size: uint64(targetInfo.Size())}
		// Backfill the target digest after scanning the target exactly once.
		if _, err := out.Seek(int64(binary.Size(h)), io.SeekStart); err != nil {
			return err
		}
		records := encoder{w: bufio.NewWriterSize(out, 64<<10)}
		targetHash, err := scan(target, targetInfo.Size(), minChunk, func(_ uint32, data []byte) error {
			offset, found := index[sha256.Sum256(data)]
			return records.add(data, offset, found)
		})
		if err != nil {
			return err
		}
		if err := records.flush(); err != nil {
			return err
		}
		if err := records.w.WriteByte(opEnd); err != nil {
			return err
		}
		if err := records.w.Flush(); err != nil {
			return err
		}
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return err
		}
		h.Target = targetHash
		return binary.Write(out, binary.BigEndian, &h)
	})
}

// A rolling Gear hash selects content-defined chunk boundaries. Insertions
// such as a new ZIP entry therefore only disturb nearby matches. The CRC table
// supplies deterministic per-byte weights. Only SHA-256 decides chunk equality.
var weights = crc64.MakeTable(crc64.ECMA)

func scan(f *os.File, size int64, minChunk int, visit func(uint32, []byte) error) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	digest := sha256.New()
	r := bufio.NewReaderSize(io.TeeReader(io.LimitReader(f, size), digest), 128<<10)
	threshold := ^uint64(0) / uint64(2*minChunk)
	for pos := int64(0); pos < size; {
		data, err := r.Peek(int(min(size-pos, int64(8*minChunk))))
		if err != nil {
			return sum, err
		}
		var gear uint64
		for i := minChunk - 1; i < len(data); i++ {
			gear = (gear << 1) + weights[data[i]]
			if gear <= threshold {
				data = data[:i+1]
				break
			}
		}
		if err := visit(uint32(pos), data); err != nil {
			return sum, err
		}
		pos += int64(len(data))
		// Peek guarantees these bytes are already buffered.
		r.Discard(len(data))
	}
	digest.Sum(sum[:0])
	return sum, nil
}

// Coalesce adjoining copies and literals. A long unchanged run becomes one
// seek on the receiver, even when it contains thousands of matched chunks.
type encoder struct {
	w              *bufio.Writer
	offset, length uint32
	literal        []byte
	written        int64
}

func (e *encoder) add(data []byte, offset uint32, match bool) error {
	if match && e.length != 0 && e.offset+e.length == offset {
		e.length += uint32(len(data))
		return nil
	}
	if e.length != 0 || match || len(e.literal)+len(data) > 128<<10 {
		if err := e.flush(); err != nil {
			return err
		}
	}
	if match {
		e.offset, e.length = offset, uint32(len(data))
	} else {
		e.literal = append(e.literal, data...)
	}
	return nil
}

func (e *encoder) flush() error {
	if e.length == 0 && len(e.literal) == 0 {
		return nil
	}
	var buf [13]byte
	var record []byte
	if e.length > 0 {
		buf[0] = opCopy
		binary.BigEndian.PutUint64(buf[1:9], uint64(e.offset))
		binary.BigEndian.PutUint32(buf[9:], e.length)
		record = buf[:]
	} else {
		buf[0] = opData
		binary.BigEndian.PutUint32(buf[1:5], uint32(len(e.literal)))
		record = buf[:5]
	}
	e.written += int64(len(record) + len(e.literal))
	if e.written+int64(binary.Size(header{}))+1 > MaxFileSize {
		return errors.New("delta patch exceeds size limit")
	}
	if _, err := e.w.Write(record); err != nil {
		return err
	}
	if _, err := e.w.Write(e.literal); err != nil {
		return err
	}
	e.literal = e.literal[:0]
	e.length = 0
	return nil
}
