package asdfio

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecodeLZ4Block(t *testing.T) {
	long := strings.Repeat("x", 20)
	tests := []struct {
		name string
		src  []byte
		want string
	}{
		{name: "literals only", src: append([]byte{0x50}, "hello"...), want: "hello"},
		{name: "extended literal length", src: append([]byte{0xF0, 5}, long...), want: long},
		{
			// "ab", then a 6-byte match at offset 2 (overlaps its own output),
			// then a final literal-only sequence.
			name: "overlapping match",
			src:  []byte{0x22, 'a', 'b', 2, 0, 0x10, 'c'},
			want: "ababababc",
		},
		{
			// 4 literals, then a non-overlapping 19-byte match (15+0 extended)
			// at offset 4.
			name: "extended match length",
			src:  []byte{0x4F, 'w', 'x', 'y', 'z', 4, 0, 0, 0x00},
			want: "wxyz" + strings.Repeat("wxyz", 4) + "wxy",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dst := make([]byte, len(tt.want))
			if err := decodeLZ4Block(tt.src, dst); err != nil {
				t.Fatalf("decodeLZ4Block: %v", err)
			}
			if string(dst) != tt.want {
				t.Fatalf("decoded %q, want %q", dst, tt.want)
			}
		})
	}
}

func TestDecodeLZ4BlockRejectsCorruptInput(t *testing.T) {
	tests := []struct {
		name string
		src  []byte
		size int
	}{
		{name: "zero offset", src: []byte{0x10, 'a', 0, 0}, size: 5},
		{name: "offset before output start", src: []byte{0x10, 'a', 2, 0}, size: 5},
		{name: "truncated offset", src: []byte{0x10, 'a', 1}, size: 5},
		{name: "literal past input", src: []byte{0x50, 'a', 'b'}, size: 5},
		{name: "literal past output", src: append([]byte{0x50}, "hello"...), size: 3},
		{name: "match past output", src: []byte{0x1F, 'a', 1, 0, 10}, size: 8},
		{name: "short output", src: append([]byte{0x30}, "abc"...), size: 5},
		{name: "truncated literal length", src: []byte{0xF0}, size: 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := decodeLZ4Block(tt.src, make([]byte, tt.size)); err == nil {
				t.Fatalf("decodeLZ4Block accepted corrupt input")
			}
		})
	}
}

// literalLZ4Block encodes data as one literal-only lz4 sequence.
func literalLZ4Block(data []byte) []byte {
	var out []byte
	if len(data) < 15 {
		out = append(out, byte(len(data))<<4)
	} else {
		out = append(out, 0xF0)
		rest := len(data) - 15
		for rest >= 255 {
			out = append(out, 255)
			rest -= 255
		}
		out = append(out, byte(rest))
	}
	return append(out, data...)
}

// asdfLZ4Payload builds the asdf lz4 block payload layout: per chunk a
// big-endian stored length, a little-endian uncompressed size and the block.
func asdfLZ4Payload(chunks ...[]byte) []byte {
	var out []byte
	for _, c := range chunks {
		block := literalLZ4Block(c)
		var head [8]byte
		binary.BigEndian.PutUint32(head[:4], uint32(4+len(block)))
		binary.LittleEndian.PutUint32(head[4:], uint32(len(c)))
		out = append(out, head[:]...)
		out = append(out, block...)
	}
	return out
}

func TestPayloadReaderStreamsMultiChunkLZ4AndVerifiesStoredChecksum(t *testing.T) {
	want := make([]byte, 0, 3000)
	for i := 0; i < cap(want); i++ {
		want = append(want, byte(i*7))
	}
	stored := asdfLZ4Payload(want[:1000], want[1000:2500], want[2500:])
	const offset = 13
	file := append(make([]byte, offset), stored...)
	sum := md5.Sum(stored)
	b := Block{PayloadOffset: offset, Size: int64(len(stored)), DataSize: int64(len(want)), Compression: compressionLZ4, Checksum: sum}

	p := newPayloadReader(bytes.NewReader(file), b)
	got := make([]byte, len(want))
	// Rows of 7 bytes straddle every chunk boundary.
	for i := 0; i < len(got); i += 7 {
		end := min(i+7, len(got))
		if _, err := io.ReadFull(p, got[i:end]); err != nil {
			t.Fatalf("read at %d: %v", i, err)
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("decoded payload differs from source")
	}
	if err := p.finish(); err != nil {
		t.Fatalf("finish: %v", err)
	}

	b.Checksum[0] ^= 0xff
	p = newPayloadReader(bytes.NewReader(file), b)
	if _, err := io.ReadFull(p, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := p.finish(); err == nil {
		t.Fatalf("finish accepted a checksum mismatch")
	}
}

func TestPayloadReaderRejectsOversizedChunk(t *testing.T) {
	stored := asdfLZ4Payload([]byte("abcdef"))
	b := Block{Size: int64(len(stored)), DataSize: 3, Compression: compressionLZ4}
	if _, err := io.ReadAll(newPayloadReader(bytes.NewReader(stored), b)); err == nil {
		t.Fatalf("payload reader accepted a chunk larger than the declared data size")
	}
}

func TestFloat16ToFloat32(t *testing.T) {
	tests := []struct {
		bits uint16
		want float32
	}{
		{0x0000, 0},
		{0x3c00, 1},
		{0xc000, -2},
		{0x3555, 0.333251953125},
		{0x7bff, 65504},
		{0x0001, float32(math.Ldexp(1, -24))},
		{0x03ff, float32(math.Ldexp(1023, -24))},
		{0x0400, float32(math.Ldexp(1, -14))},
		{0x7c00, float32(math.Inf(1))},
		{0xfc00, float32(math.Inf(-1))},
	}
	for _, tt := range tests {
		if got := float16ToFloat32(tt.bits); got != tt.want {
			t.Fatalf("float16ToFloat32(%#04x) = %v, want %v", tt.bits, got, tt.want)
		}
	}
	if got := float16ToFloat32(0x8000); got != 0 || !math.Signbit(float64(got)) {
		t.Fatalf("float16ToFloat32(0x8000) = %v, want -0", got)
	}
	if got := float16ToFloat32(0x7e00); !math.IsNaN(float64(got)) {
		t.Fatalf("float16ToFloat32(0x7e00) = %v, want NaN", got)
	}
}

// lz4TestBlock is one ASDF block for writeLZ4ASDF: stored bytes, the declared
// uncompressed size, and whether it is lz4 compressed and checksummed.
type lz4TestBlock struct {
	stored   []byte
	dataSize int64
	lz4      bool
	checksum bool
}

// writeLZ4ASDF writes an ASDF file with the given YAML tree and blocks using
// literal block framing (independent of the parser constants).
func writeLZ4ASDF(t *testing.T, tree string, blocks ...lz4TestBlock) string {
	t.Helper()
	out := []byte("#ASDF 1.0.0\n#ASDF_STANDARD 1.6.0\n" + tree + "\n...\n")
	for _, b := range blocks {
		h := make([]byte, 54)
		h[0], h[1], h[2], h[3] = 0xd3, 0x42, 0x4c, 0x4b
		binary.BigEndian.PutUint16(h[4:], 48)
		if b.lz4 {
			copy(h[10:14], "lz4\x00")
		}
		binary.BigEndian.PutUint64(h[14:], uint64(len(b.stored)))
		binary.BigEndian.PutUint64(h[22:], uint64(len(b.stored)))
		binary.BigEndian.PutUint64(h[30:], uint64(b.dataSize))
		if b.checksum {
			sum := md5.Sum(b.stored)
			copy(h[38:54], sum[:])
		}
		out = append(out, h...)
		out = append(out, b.stored...)
	}
	path := filepath.Join(t.TempDir(), "lz4.asdf")
	if err := os.WriteFile(path, out, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Chunk boundaries of a compressed block do not line up with rows; a row that
// straddles two chunks must be stitched exactly, for big-endian float32,
// float16 and uncompressed dq planes in the same file.
func TestReadArrayStreamsLZ4ChunksSplitMidRow(t *testing.T) {
	const w, h = 5, 3
	want := make([]float32, w*h)
	data := make([]byte, 0, 4*w*h)
	for i := range want {
		want[i] = float32(i)*1.25 - 3
		data = binary.BigEndian.AppendUint32(data, math.Float32bits(want[i]))
	}
	// float16 values 0.5, 1, 1.5, ... are exact.
	errWant := make([]float32, w*h)
	errData := make([]byte, 0, 2*w*h)
	for i := range errWant {
		errWant[i] = float32(i+1) * 0.5
		errData = binary.LittleEndian.AppendUint16(errData, float32ToHalfExact(t, errWant[i]))
	}
	dq := make([]byte, 0, 4*w*h)
	for i := 0; i < w*h; i++ {
		dq = binary.LittleEndian.AppendUint32(dq, uint32(i%3))
	}
	tree := `asdf_standard: 1.6.0
data: !core/ndarray-1.0.0 {source: 0, datatype: float32, byteorder: big, shape: [3, 5]}
err: !core/ndarray-1.0.0 {source: 1, datatype: float16, byteorder: little, shape: [3, 5]}
dq: !core/ndarray-1.0.0 {source: 2, datatype: uint32, byteorder: little, shape: [3, 5]}`
	path := writeLZ4ASDF(t, tree,
		lz4TestBlock{stored: asdfLZ4Payload(data[:7], data[7:30], data[30:]), dataSize: int64(len(data)), lz4: true, checksum: true},
		lz4TestBlock{stored: asdfLZ4Payload(errData[:11], errData[11:]), dataSize: int64(len(errData)), lz4: true, checksum: true},
		lz4TestBlock{stored: dq, dataSize: int64(len(dq)), checksum: true},
	)
	d, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, _, err := d.ReadArray("data")
	if err != nil {
		t.Fatalf("ReadArray(data): %v", err)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("data[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	gotErr, _, err := d.ReadArray("err")
	if err != nil {
		t.Fatalf("ReadArray(err): %v", err)
	}
	for i := range errWant {
		if gotErr[i] != errWant[i] {
			t.Fatalf("err[%d] = %v, want %v", i, gotErr[i], errWant[i])
		}
	}
	_, gotDQ, err := d.ReadArray("dq")
	if err != nil {
		t.Fatalf("ReadArray(dq): %v", err)
	}
	for i, v := range gotDQ {
		if v != uint32(i%3) {
			t.Fatalf("dq[%d] = %d, want %d", i, v, i%3)
		}
	}
}

// float32ToHalfExact encodes a normal float32 that is exactly representable in
// binary16.
func float32ToHalfExact(t *testing.T, v float32) uint16 {
	t.Helper()
	bits := math.Float32bits(v)
	exp := int(bits>>23&0xff) - 127 + 15
	if bits&0x1fff != 0 || exp <= 0 || exp >= 31 {
		t.Fatalf("%v is not an exact normal half", v)
	}
	return uint16(bits>>16&0x8000) | uint16(exp)<<10 | uint16(bits>>13&0x3ff)
}

// Corrupt compressed payloads must surface as errors from StreamArray, never
// as a panic, a silent short read or an accepted checksum.
func TestStreamArrayRejectsCorruptLZ4Payload(t *testing.T) {
	data := make([]byte, 24)
	for i := range data {
		data[i] = byte(i + 1)
	}
	good := asdfLZ4Payload(data[:10], data[10:])
	tests := []struct {
		name     string
		stored   []byte
		checksum []byte // stored bytes the checksum is computed over; nil = stored
	}{
		{name: "truncated chunk", stored: good[:len(good)-3]},
		{name: "missing second chunk", stored: asdfLZ4Payload(data[:10])},
		{name: "chunk length beyond block", stored: append([]byte{0xff, 0xff, 0xff, 0xff}, good[4:]...)},
		{name: "chunk length below size prefix", stored: append([]byte{0, 0, 0, 2}, good[4:]...)},
		{name: "zero uncompressed size", stored: func() []byte {
			b := append([]byte(nil), good...)
			binary.LittleEndian.PutUint32(b[4:], 0)
			return b
		}()},
		{name: "chunk decodes short of declared size", stored: func() []byte {
			b := append([]byte(nil), good...)
			binary.LittleEndian.PutUint32(b[4:], 11)
			return b
		}()},
		{name: "checksum covers uncompressed bytes instead of stored bytes", stored: good, checksum: data},
	}
	tree := "asdf_standard: 1.6.0\ndata: !core/ndarray-1.0.0 {source: 0, datatype: float32, byteorder: little, shape: [2, 3]}"
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeLZ4ASDF(t, tree, lz4TestBlock{stored: tt.stored, dataSize: int64(len(data)), lz4: true, checksum: true})
			if tt.checksum != nil {
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				at := bytes.Index(b, []byte("\xd3BLK"))
				sum := md5.Sum(tt.checksum)
				copy(b[at+38:], sum[:])
				if err := os.WriteFile(path, b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			d, err := Open(path)
			if err != nil {
				return // rejected at open is acceptable
			}
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("StreamArray panicked: %v", r)
				}
			}()
			err = d.StreamArray(context.Background(), "data", func(int, []float32, []uint32) error { return nil })
			if err == nil {
				t.Fatalf("StreamArray accepted corrupt lz4 payload")
			}
		})
	}
}

// A compressed block's declared uncompressed size is attacker controlled and
// is the size ReadArray allocates. lz4 cannot expand data by more than about
// 255x, so a tiny block that claims an enormous array must be rejected at
// Open instead of turning into a multi-gigabyte (or out-of-range) allocation.
func TestOpenRejectsLZ4BlockClaimingImplausibleDataSize(t *testing.T) {
	stored := asdfLZ4Payload([]byte("abcd"))
	const side = 1 << 31 // largest dimension the descriptor accepts
	tree := fmt.Sprintf("asdf_standard: 1.6.0\ndata: !core/ndarray-1.0.0 {source: 0, datatype: float32, byteorder: little, shape: [%d, %d]}", side, side)
	// expectedBytes saturates to MaxInt64 on overflow, so a block declaring
	// MaxInt64 passes the exact-size check.
	path := writeLZ4ASDF(t, tree, lz4TestBlock{stored: stored, dataSize: math.MaxInt64, lz4: true})
	d, err := Open(path)
	if err != nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Open admitted a %d-byte lz4 block declaring %d bytes; ReadArray panicked: %v", len(stored), int64(math.MaxInt64), r)
		}
	}()
	t.Errorf("Open admitted a %d-byte lz4 block declaring %d uncompressed bytes", len(stored), d.Blocks[0].DataSize)
	if _, _, err := d.ReadArray("data"); err == nil {
		t.Fatalf("ReadArray accepted the implausible block")
	}
}

// decodeLZ4Block must never panic, whatever the input; mutate valid blocks
// deterministically and decode them into outputs of several sizes.
func TestDecodeLZ4BlockNeverPanicsOnMutatedInput(t *testing.T) {
	seeds := [][]byte{
		{0x22, 'a', 'b', 2, 0, 0x10, 'c'},
		{0x4F, 'w', 'x', 'y', 'z', 4, 0, 0, 0x00},
		append([]byte{0xF0, 5}, strings.Repeat("x", 20)...),
		{0xFF, 255, 255, 1, 'a', 1, 0, 255, 255, 7},
	}
	rng := rand.New(rand.NewSource(1))
	for _, seed := range seeds {
		for iter := 0; iter < 2000; iter++ {
			src := append([]byte(nil), seed...)
			for m := rng.Intn(4) + 1; m > 0; m-- {
				src[rng.Intn(len(src))] = byte(rng.Intn(256))
			}
			if rng.Intn(4) == 0 {
				src = src[:rng.Intn(len(src)+1)]
			}
			for _, size := range []int{0, 1, 9, 19, 23, 600} {
				func() {
					defer func() {
						if r := recover(); r != nil {
							t.Fatalf("decodeLZ4Block(%v, %d) panicked: %v", src, size, r)
						}
					}()
					_ = decodeLZ4Block(src, make([]byte, size))
				}()
			}
		}
	}
}

func FuzzDecodeLZ4Block(f *testing.F) {
	f.Add([]byte{0x22, 'a', 'b', 2, 0, 0x10, 'c'}, 9)
	f.Add([]byte{0x4F, 'w', 'x', 'y', 'z', 4, 0, 0, 0x00}, 23)
	f.Add([]byte{0xF0}, 20)
	f.Fuzz(func(t *testing.T, src []byte, size int) {
		if size < 0 || size > 1<<16 {
			return
		}
		_ = decodeLZ4Block(src, make([]byte, size))
	})
}
