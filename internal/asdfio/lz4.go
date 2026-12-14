package asdfio

import (
	"bufio"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
)

// compressionLZ4 is the ASDF block-header compression code written by the
// python asdf library's lz4 compressor (used by the Roman pipeline).
var compressionLZ4 = [4]byte{'l', 'z', '4', 0}

// maxLZ4ChunkSize bounds the uncompressed size of one ASDF lz4 chunk. The asdf
// library writes 4 MiB chunks; the bound only rejects corrupt size prefixes
// before they turn into a huge allocation.
const maxLZ4ChunkSize = 64 << 20

// decodeLZ4Block decodes one lz4 block-format payload (no frame header) into
// dst, which must have exactly the uncompressed length. Every literal and match
// copy is bounds-checked, so corrupt input returns an error instead of
// panicking or reading outside src/dst.
func decodeLZ4Block(src, dst []byte) error {
	si, di := 0, 0
	for si < len(src) {
		token := src[si]
		si++
		literals := int(token >> 4)
		if literals == 15 {
			for {
				if si >= len(src) {
					return errors.New("lz4: truncated literal length")
				}
				b := src[si]
				si++
				literals += int(b)
				if literals > len(dst) {
					return errors.New("lz4: literal length exceeds output")
				}
				if b != 255 {
					break
				}
			}
		}
		if literals > len(src)-si || literals > len(dst)-di {
			return errors.New("lz4: literal run out of bounds")
		}
		copy(dst[di:], src[si:si+literals])
		si += literals
		di += literals
		if si == len(src) {
			break // the last sequence carries literals only
		}
		if len(src)-si < 2 {
			return errors.New("lz4: truncated match offset")
		}
		offset := int(binary.LittleEndian.Uint16(src[si:]))
		si += 2
		if offset == 0 || offset > di {
			return fmt.Errorf("lz4: invalid match offset %d at output %d", offset, di)
		}
		match := int(token & 15)
		if match == 15 {
			for {
				if si >= len(src) {
					return errors.New("lz4: truncated match length")
				}
				b := src[si]
				si++
				match += int(b)
				if match > len(dst) {
					return errors.New("lz4: match length exceeds output")
				}
				if b != 255 {
					break
				}
			}
		}
		match += 4
		if match > len(dst)-di {
			return errors.New("lz4: match run out of bounds")
		}
		from := di - offset
		if offset >= match {
			copy(dst[di:di+match], dst[from:from+match])
		} else {
			// Overlapping copy repeats the last offset bytes, so it must run
			// forward byte by byte.
			for k := 0; k < match; k++ {
				dst[di+k] = dst[from+k]
			}
		}
		di += match
	}
	if di != len(dst) {
		return fmt.Errorf("lz4: decoded %d bytes, block header declares %d", di, len(dst))
	}
	return nil
}

// payloadReader yields the uncompressed bytes of one ASDF block while hashing
// the stored bytes for the block checksum. For lz4 blocks only one chunk is
// held in memory at a time, so a 4088x4088 plane streams through about 8 MiB.
type payloadReader struct {
	block      Block
	source     io.ReaderAt
	stored     *bufio.Reader
	hash       hash.Hash
	compressed bool
	remaining  int64 // uncompressed bytes not yet returned

	chunk    []byte // compressed chunk scratch
	out      []byte // decoded chunk
	outStart int
}

func newPayloadReader(r io.ReaderAt, b Block) *payloadReader {
	h := md5.New()
	section := io.NewSectionReader(r, b.PayloadOffset, b.Size)
	return &payloadReader{
		block:      b,
		source:     r,
		stored:     bufio.NewReaderSize(io.TeeReader(section, h), int(min(max(b.Size, 16), 1<<20))),
		hash:       h,
		compressed: b.Compression == compressionLZ4,
		remaining:  b.DataSize,
	}
}

// skipChecksum stops hashing the stored bytes; finish then only checks that
// the block was fully decoded. It must be called before the first Read, for a
// block whose checksum was already verified.
func (p *payloadReader) skipChecksum() {
	section := io.NewSectionReader(p.source, p.block.PayloadOffset, p.block.Size)
	p.stored = bufio.NewReaderSize(section, int(min(max(p.block.Size, 16), 1<<20)))
	p.hash = nil
}

func (p *payloadReader) Read(buf []byte) (int, error) {
	if p.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(buf)) > p.remaining {
		buf = buf[:p.remaining]
	}
	if !p.compressed {
		n, err := p.stored.Read(buf)
		p.remaining -= int64(n)
		if err == io.EOF && p.remaining > 0 {
			err = io.ErrUnexpectedEOF
		}
		return n, err
	}
	if p.outStart >= len(p.out) {
		if err := p.nextChunk(); err != nil {
			return 0, err
		}
	}
	n := copy(buf, p.out[p.outStart:])
	p.outStart += n
	p.remaining -= int64(n)
	return n, nil
}

// nextChunk reads one asdf lz4 chunk: a big-endian uint32 stored length, then
// an lz4 block prefixed by its little-endian uint32 uncompressed size.
func (p *payloadReader) nextChunk() error {
	var head [4]byte
	if _, err := io.ReadFull(p.stored, head[:]); err != nil {
		return fmt.Errorf("lz4 chunk length: %w", unexpected(err))
	}
	stored := int64(binary.BigEndian.Uint32(head[:]))
	if stored < 4 || stored > p.block.Size {
		return fmt.Errorf("lz4 chunk length %d is invalid", stored)
	}
	if int64(cap(p.chunk)) < stored {
		p.chunk = make([]byte, stored)
	}
	chunk := p.chunk[:stored]
	if _, err := io.ReadFull(p.stored, chunk); err != nil {
		return fmt.Errorf("lz4 chunk: %w", unexpected(err))
	}
	size := int64(binary.LittleEndian.Uint32(chunk))
	if size <= 0 || size > maxLZ4ChunkSize || size > p.remaining {
		return fmt.Errorf("lz4 chunk declares %d uncompressed bytes, %d remain", size, p.remaining)
	}
	if int64(cap(p.out)) < size {
		p.out = make([]byte, size)
	}
	p.out = p.out[:size]
	p.outStart = 0
	return decodeLZ4Block(chunk[4:], p.out)
}

// finish drains any stored bytes the decoder did not need and verifies the
// block checksum (an MD5 of the stored, possibly compressed, bytes).
func (p *payloadReader) finish() error {
	if p.remaining > 0 {
		return fmt.Errorf("ASDF block %d ended with %d undecoded bytes", p.block.Index, p.remaining)
	}
	if p.hash == nil {
		return nil
	}
	if _, err := io.Copy(io.Discard, p.stored); err != nil {
		return err
	}
	return verifyDigest(p.hash.Sum(nil), p.block.Checksum[:])
}

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}
