// Package asdfio validates and reads the subset of ASDF used by calibrated
// imaging products: the JWST ImageModel and the Roman WFI wfi_image model.
// Array payloads are decoded only on request, streaming one row at a time.
package asdfio

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

const (
	Magic                     = "#ASDF"
	SupportedVersion          = "1.0.0"
	SupportedStandard         = "1.6.0"
	blockMagic         uint32 = 0xD3424C4B // D3BLK
	blockRemainderSize        = 48
	blockPreambleSize         = 6
	maxHeader                 = 64 << 20
)

type Block struct {
	Index                                  int
	Offset, PayloadOffset, Size, Allocated int64
	// DataSize is the uncompressed byte count; it equals Size for
	// uncompressed blocks.
	DataSize    int64
	Flags       uint32
	Compression [4]byte
	Checksum    [16]byte
}
type Array struct {
	Role             string
	Tag              string
	Source           int
	DType, ByteOrder string
	Shape            []int64
	Block            Block
}
type Document struct {
	Path              string
	Version, Standard string
	Root              *yaml.Node
	// Model is the mapping that holds the arrays and "meta": the document
	// root for JWST, the "roman" node for Roman WFI.
	Model *yaml.Node
	// Roman reports a Roman WFI wfi_image model.
	Roman  bool
	Arrays map[string]Array
	Blocks []Block
	// verified records the blocks whose checksum this document has already
	// verified, so a block read again through the same document (or a
	// PixelIndex of it) is not hashed again. Nil means always verify.
	verified *verifiedBlocks
}

// verifiedBlocks is the set of block indexes whose checksum has been verified.
type verifiedBlocks struct {
	mu   sync.Mutex
	done map[int]bool
}

func (v *verifiedBlocks) has(index int) bool {
	if v == nil {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.done[index]
}

func (v *verifiedBlocks) add(index int) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.done == nil {
		v.done = map[int]bool{}
	}
	v.done[index] = true
}

// PixelIndex returns a copy of the document that keeps only what array reads
// need (the array descriptors and block table) and drops the parsed YAML tree,
// which for Roman files is tens of megabytes of nodes. It shares the record of
// verified block checksums with d. Metadata and GWCS compilation need the full
// document.
func (d *Document) PixelIndex() *Document {
	return &Document{
		Path:     d.Path,
		Version:  d.Version,
		Standard: d.Standard,
		Roman:    d.Roman,
		Arrays:   d.Arrays,
		Blocks:   d.Blocks,
		verified: d.verified,
	}
}

// Open validates an ASDF container and the observed JWST ImageModel profile.
// No block payload is read or allocated.
func Open(path string) (*Document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Parse(f, path)
}

func Parse(r io.ReaderAt, path string) (*Document, error) {
	h, err := readHeader(r)
	if err != nil {
		return nil, err
	}
	root := new(yaml.Node)
	if err := yaml.Unmarshal(h.yaml, root); err != nil {
		return nil, fmt.Errorf("invalid ASDF YAML header: %w", err)
	}
	d := &Document{Path: path, Version: h.version, Standard: h.standard, Root: root, Arrays: map[string]Array{}, verified: &verifiedBlocks{}}
	if d.Version != SupportedVersion {
		return nil, fmt.Errorf("unsupported ASDF version %q (supported %s)", d.Version, SupportedVersion)
	}
	if d.Standard != SupportedStandard {
		return nil, fmt.Errorf("unsupported ASDF standard %q (supported %s)", d.Standard, SupportedStandard)
	}
	blocks, err := scanBlocks(r, h.start)
	if err != nil {
		return nil, err
	}
	d.Blocks = blocks
	if err := validateTree(root, d); err != nil {
		return nil, err
	}
	return d, nil
}

type header struct {
	yaml              []byte
	start             int64
	version, standard string
}

func readHeader(r io.ReaderAt) (header, error) {
	var b []byte
	// Roman headers carry megabytes of pipeline logs, so read in large chunks
	// and search only the newly read bytes (plus a terminator-sized overlap).
	chunk := make([]byte, 256<<10)
	for len(b) < maxHeader {
		want := maxHeader - len(b)
		if want > len(chunk) {
			want = len(chunk)
		}
		n, err := r.ReadAt(chunk[:want], int64(len(b)))
		searchFrom := max(len(b)-4, 0)
		b = append(b, chunk[:n]...)
		if end := bytes.Index(b[searchFrom:], []byte("\n...\n")); end >= 0 {
			b = b[:searchFrom+end+5]
			break
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return header{}, err
		}
		if n == 0 {
			break
		}
	}
	if len(b) < 6 || !bytes.HasPrefix(b, []byte(Magic)) {
		return header{}, errors.New("not an ASDF file: missing #ASDF magic")
	}
	lineEnd := bytes.IndexByte(b, '\n')
	if lineEnd < 0 {
		return header{}, errors.New("ASDF header missing version line")
	}
	version := strings.TrimSpace(string(b[len(Magic):lineEnd]))
	standardLineStart := lineEnd + 1
	standardLineEnd := bytes.IndexByte(b[standardLineStart:], '\n')
	if standardLineEnd < 0 {
		return header{}, errors.New("ASDF header missing standard version line")
	}
	standardLineEnd += standardLineStart
	const standardPrefix = "#ASDF_STANDARD "
	standardLine := string(b[standardLineStart:standardLineEnd])
	if !strings.HasPrefix(standardLine, standardPrefix) {
		return header{}, errors.New("ASDF header missing #ASDF_STANDARD directive")
	}
	standard := strings.TrimSpace(strings.TrimPrefix(standardLine, standardPrefix))
	if standard == "" {
		return header{}, errors.New("ASDF header missing standard version")
	}
	end := bytes.Index(b, []byte("\n...\n"))
	if end < 0 {
		return header{}, errors.New("ASDF YAML header terminator not found")
	}
	yamlStart := lineEnd + 1
	// Parse unmarshals these bytes once; a second validity pass here would
	// double the cost of the multi-megabyte Roman headers.
	y := b[yamlStart : end+5]
	return header{yaml: y, start: int64(end + 5), version: version, standard: standard}, nil
}

func scanBlocks(r io.ReaderAt, start int64) ([]Block, error) {
	info, ok := r.(interface{ Stat() (os.FileInfo, error) })
	if !ok {
		return nil, errors.New("ASDF reader must provide file size")
	}
	st, err := info.Stat()
	if err != nil {
		return nil, err
	}
	if start < 0 || start > st.Size() {
		return nil, errors.New("invalid ASDF block start")
	}
	var out []Block
	var pos = start
	buf := make([]byte, 4)
	for pos+4 <= st.Size() {
		if _, err := r.ReadAt(buf, pos); err != nil {
			break
		}
		if binary.BigEndian.Uint32(buf) != blockMagic {
			pos++
			continue
		}
		pre := make([]byte, blockPreambleSize)
		if _, err := r.ReadAt(pre, pos); err != nil {
			return nil, fmt.Errorf("ASDF block header at %d: %w", pos, err)
		}
		headerSize := int64(binary.BigEndian.Uint16(pre[4:6]))
		if headerSize < blockRemainderSize || headerSize > st.Size()-pos-blockPreambleSize {
			return nil, fmt.Errorf("invalid ASDF block header size %d at offset %d", headerSize, pos)
		}
		if headerSize != blockRemainderSize {
			return nil, fmt.Errorf("unsupported ASDF block header size %d at offset %d", headerSize, pos)
		}
		h := make([]byte, blockPreambleSize+int(headerSize))
		copy(h, pre)
		if _, err := r.ReadAt(h[blockPreambleSize:], pos+blockPreambleSize); err != nil {
			return nil, fmt.Errorf("ASDF block header at %d: %w", pos, err)
		}
		flags := binary.BigEndian.Uint32(h[6:10])
		compression := h[10:14]
		allocated := int64(binary.BigEndian.Uint64(h[14:22]))
		size := int64(binary.BigEndian.Uint64(h[22:30]))
		dataSize := int64(binary.BigEndian.Uint64(h[30:38]))
		compressed := bytes.Equal(compression, compressionLZ4[:])
		if !compressed && !bytes.Equal(compression, []byte{0, 0, 0, 0}) {
			return nil, fmt.Errorf("unsupported ASDF block compression %q at offset %d", strings.TrimRight(string(compression), "\x00"), pos)
		}
		if flags != 0 {
			return nil, fmt.Errorf("unsupported ASDF block flags 0x%x at offset %d", flags, pos)
		}
		// lz4 expands at most about 255x per stored byte; a larger declared
		// size is corrupt and would otherwise drive a huge allocation.
		if compressed && dataSize > size*256 {
			return nil, fmt.Errorf("ASDF lz4 block at offset %d declares %d bytes from %d stored", pos, dataSize, size)
		}
		if size < 0 || dataSize < 0 || (!compressed && dataSize != size) || allocated < size || allocated > st.Size()-pos-blockPreambleSize-headerSize {
			return nil, fmt.Errorf("invalid ASDF block size at offset %d", pos)
		}
		b := Block{Index: len(out), Offset: pos, PayloadOffset: pos + blockPreambleSize + headerSize, Size: size, Allocated: allocated, DataSize: dataSize, Flags: flags}
		copy(b.Compression[:], compression)
		copy(b.Checksum[:], h[38:54])
		out = append(out, b)
		pos += blockPreambleSize + headerSize + allocated
	}
	return out, nil
}

func validateTree(root *yaml.Node, d *Document) error {
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		return errors.New("ASDF YAML root is missing")
	}
	n := root.Content[0]
	if n.Kind != yaml.MappingNode {
		return errors.New("ASDF YAML root must be a mapping")
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "roman" {
			model := resolveAlias(n.Content[i+1])
			if model == nil || model.Kind != yaml.MappingNode || !strings.Contains(model.Tag, "/roman/tags/wfi_image-") {
				return fmt.Errorf("unsupported Roman ASDF model (tag %q); only wfi_image is supported", model.Tag)
			}
			n = model
			d.Roman = true
			break
		}
	}
	d.Model = n
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i], n.Content[i+1]
		role := key.Value
		if role != "data" && role != "dq" && role != "err" && role != "var_flat" && role != "var_poisson" && role != "var_rnoise" {
			continue
		}
		a, err := arrayFromNode(role, val)
		if err != nil {
			return err
		}
		if a.Source < 0 || a.Source >= len(d.Blocks) {
			return fmt.Errorf("ASDF %s source block %d is unavailable", role, a.Source)
		}
		a.Block = d.Blocks[a.Source]
		if want := expectedBytes(a); want == 1<<63-1 || a.Block.DataSize != want {
			return fmt.Errorf("ASDF %s block %d is %d bytes, need exactly %d for shape and datatype", role, a.Source, a.Block.DataSize, expectedBytes(a))
		}
		d.Arrays[role] = a
	}
	if _, ok := d.Arrays["data"]; !ok {
		if d.Roman {
			return errors.New("Roman ASDF wfi_image missing data array")
		}
		return errors.New("JWST ASDF ImageModel missing data array")
	}
	return nil
}

func expectedBytes(a Array) int64 {
	if len(a.Shape) != 2 {
		return 0
	}
	bytesPerSample := int64(sampleBytes(a.DType))
	var count int64 = 1
	for _, dimension := range a.Shape {
		if dimension <= 0 || count > (1<<63-1)/dimension {
			return 1<<63 - 1
		}
		count *= dimension
	}
	if count > (1<<63-1)/bytesPerSample {
		return 1<<63 - 1
	}
	return count * bytesPerSample
}

func arrayFromNode(role string, n *yaml.Node) (Array, error) {
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n.Kind != yaml.MappingNode {
		return Array{}, fmt.Errorf("ASDF %s must be an ndarray descriptor", role)
	}
	a := Array{Role: role, Tag: n.Tag}
	if !strings.Contains(n.Tag, "ndarray") {
		return a, fmt.Errorf("ASDF %s has unsupported tag %q", role, n.Tag)
	}
	seen := make(map[string]bool, 4)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i].Value, n.Content[i+1]
		switch k {
		case "source", "datatype", "byteorder", "shape":
			if seen[k] {
				return a, fmt.Errorf("ASDF %s descriptor repeats %s", role, k)
			}
			seen[k] = true
		}
		switch k {
		case "source":
			if v.Kind != yaml.ScalarNode || v.Tag != "!!int" {
				return a, fmt.Errorf("ASDF %s source must be a local block index", role)
			}
			if _, e := fmt.Sscan(v.Value, &a.Source); e != nil {
				return a, fmt.Errorf("ASDF %s source: %w", role, e)
			}
		case "datatype":
			a.DType = v.Value
		case "byteorder":
			a.ByteOrder = v.Value
		case "shape":
			if v.Kind != yaml.SequenceNode {
				return a, fmt.Errorf("ASDF %s shape must be a sequence", role)
			}
			for _, x := range v.Content {
				var z int64
				if x.Tag != "!!int" {
					return a, fmt.Errorf("ASDF %s shape contains invalid dimension", role)
				}
				if _, scanErr := fmt.Sscan(x.Value, &z); scanErr != nil || z <= 0 {
					return a, fmt.Errorf("ASDF %s shape contains invalid dimension", role)
				}
				if z > 1<<31 {
					return a, fmt.Errorf("ASDF %s dimension too large", role)
				}
				a.Shape = append(a.Shape, z)
			}
		case "compression":
			return a, fmt.Errorf("ASDF %s uses unsupported compression", role)
		case "offset", "strides", "mask", "inline":
			return a, fmt.Errorf("ASDF %s uses unsupported %s", role, k)
		}
	}
	for _, key := range []string{"source", "datatype", "byteorder", "shape"} {
		if !seen[key] {
			return a, fmt.Errorf("ASDF %s descriptor is missing %s", role, key)
		}
	}
	if len(a.Shape) != 2 {
		return a, fmt.Errorf("ASDF %s must be a 2-D array", role)
	}
	// float16 is accepted for uncertainty planes only (Roman stores err and
	// variances as half precision); science data must be float32.
	if role != "dq" && a.DType != "float32" && !(a.DType == "float16" && role != "data") {
		return a, fmt.Errorf("ASDF %s datatype %q is unsupported", role, a.DType)
	}
	if role == "dq" && a.DType != "uint32" {
		return a, fmt.Errorf("ASDF dq datatype %q is unsupported", a.DType)
	}
	if a.ByteOrder != "little" && a.ByteOrder != "=" && a.ByteOrder != "big" {
		return a, fmt.Errorf("ASDF %s byteorder %q is unsupported", role, a.ByteOrder)
	}
	if role == "dq" && a.ByteOrder != "little" {
		return a, fmt.Errorf("ASDF dq byteorder %q is unsupported", a.ByteOrder)
	}
	return a, nil
}

// ReadArray decodes one supported array into a newly allocated slice. The
// block is streamed (decompressed chunk by chunk) straight into the output, so
// no full copy of the stored payload is held. The block checksum is verified
// when present.
func (d *Document) ReadArray(role string) ([]float32, []uint32, error) {
	a, ok := d.Arrays[role]
	if !ok {
		return nil, nil, fmt.Errorf("ASDF array %q is unavailable", role)
	}
	width, height := int(a.Shape[1]), int(a.Shape[0])
	var floats []float32
	var dqs []uint32
	if role == "dq" {
		dqs = make([]uint32, width*height)
	} else {
		floats = make([]float32, width*height)
	}
	err := d.StreamArray(context.Background(), role, func(y int, rowF []float32, rowDQ []uint32) error {
		if dqs != nil {
			copy(dqs[y*width:], rowDQ)
		} else {
			copy(floats[y*width:], rowF)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return floats, dqs, nil
}

// StreamArray decodes one row at a time. The callback must consume its slices
// before returning; the buffers are reused on the next row. Compressed blocks
// hold one decompressed chunk at a time.
func (d *Document) StreamArray(ctx context.Context, role string, fn func(int, []float32, []uint32) error) error {
	if fn == nil {
		return errors.New("ASDF row callback is required")
	}
	a, ok := d.Arrays[role]
	if !ok {
		return fmt.Errorf("ASDF array %q is unavailable", role)
	}
	f, err := os.Open(d.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	payload := newPayloadReader(f, a.Block)
	if d.verified.has(a.Block.Index) {
		payload.skipChecksum()
	}
	width, height := int(a.Shape[1]), int(a.Shape[0])
	buf := make([]byte, width*sampleBytes(a.DType))
	var rowF []float32
	var rowDQ []uint32
	if role == "dq" {
		rowDQ = make([]uint32, width)
	} else {
		rowF = make([]float32, width)
	}
	for y := 0; y < height; y++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(payload, buf); err != nil {
			return fmt.Errorf("ASDF %s payload row %d: %w", role, y, unexpected(err))
		}
		if err := decodeRow(a, buf, rowF, rowDQ); err != nil {
			return err
		}
		if err := fn(y, rowF, rowDQ); err != nil {
			return err
		}
	}
	if err := payload.finish(); err != nil {
		return fmt.Errorf("ASDF %s checksum: %w", role, err)
	}
	d.verified.add(a.Block.Index)
	return nil
}

func verifyChecksum(payload, checksum []byte) error {
	if checksumAbsent(checksum) {
		return nil
	}
	sum := md5.Sum(payload)
	return verifyDigest(sum[:], checksum)
}

func verifyDigest(digest, checksum []byte) error {
	if checksumAbsent(checksum) {
		return nil
	}
	if !bytes.Equal(digest, checksum) {
		return errors.New("block checksum mismatch")
	}
	return nil
}

func checksumAbsent(checksum []byte) bool {
	for _, b := range checksum {
		if b != 0 {
			return false
		}
	}
	return true
}

// sampleBytes is the stored size of one element of a supported datatype.
func sampleBytes(dtype string) int {
	if dtype == "float16" {
		return 2
	}
	return 4
}

// decodePayload decodes a whole stored array into new slices. It is kept for
// tests and small arrays; large planes use StreamArray.
func decodePayload(a Array, payload []byte) ([]float32, []uint32, error) {
	n := int(a.Shape[0] * a.Shape[1])
	if len(payload) < n*sampleBytes(a.DType) {
		return nil, nil, io.ErrUnexpectedEOF
	}
	if a.Role == "dq" {
		out := make([]uint32, n)
		return nil, out, decodeRow(a, payload, nil, out)
	}
	out := make([]float32, n)
	return out, nil, decodeRow(a, payload, out, nil)
}

// decodeRow converts stored bytes into the caller's float or dq slice (exactly
// one is non-nil), avoiding a per-row allocation.
func decodeRow(a Array, payload []byte, floats []float32, dqs []uint32) error {
	var order binary.ByteOrder = binary.LittleEndian
	if a.ByteOrder == "big" {
		order = binary.BigEndian
	} else {
		// Little-endian is what the pipelines write. Calling the concrete
		// decoder lets it inline; the interface call below costs several
		// times more per sample on 16.7M-pixel planes.
		le := binary.LittleEndian
		switch {
		case dqs != nil:
			if len(payload) < len(dqs)*4 {
				return io.ErrUnexpectedEOF
			}
			for i := range dqs {
				dqs[i] = le.Uint32(payload[i*4:])
			}
		case a.DType == "float16":
			if len(payload) < len(floats)*2 {
				return io.ErrUnexpectedEOF
			}
			for i := range floats {
				floats[i] = float16ToFloat32(le.Uint16(payload[i*2:]))
			}
		default:
			if len(payload) < len(floats)*4 {
				return io.ErrUnexpectedEOF
			}
			for i := range floats {
				floats[i] = math.Float32frombits(le.Uint32(payload[i*4:]))
			}
		}
		return nil
	}
	if dqs != nil {
		if len(payload) < len(dqs)*4 {
			return io.ErrUnexpectedEOF
		}
		for i := range dqs {
			dqs[i] = order.Uint32(payload[i*4:])
		}
		return nil
	}
	if a.DType == "float16" {
		if len(payload) < len(floats)*2 {
			return io.ErrUnexpectedEOF
		}
		for i := range floats {
			floats[i] = float16ToFloat32(order.Uint16(payload[i*2:]))
		}
		return nil
	}
	if len(payload) < len(floats)*4 {
		return io.ErrUnexpectedEOF
	}
	for i := range floats {
		floats[i] = math.Float32frombits(order.Uint32(payload[i*4:]))
	}
	return nil
}

// float16ToFloat32 converts an IEEE 754 binary16 value exactly, including
// subnormals, signed zero, infinities and NaN.
func float16ToFloat32(h uint16) float32 {
	sign := uint32(h>>15) << 31
	exp := uint32(h>>10) & 0x1f
	frac := uint32(h) & 0x3ff
	switch {
	case exp == 0 && frac == 0:
		return math.Float32frombits(sign)
	case exp == 0:
		// Subnormal: value = frac * 2^-24, exact in float32.
		v := float32(frac) * (1.0 / (1 << 24))
		if sign != 0 {
			v = -v
		}
		return v
	case exp == 0x1f:
		return math.Float32frombits(sign | 0x7f800000 | frac<<13)
	default:
		return math.Float32frombits(sign | (exp+112)<<23 | frac<<13)
	}
}
