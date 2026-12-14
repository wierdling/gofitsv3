package fitsio

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

// referenceImageBytes is the encoding the writer used before it was chunked.
func referenceImageBytes(t *testing.T, data ImageData) []byte {
	t.Helper()
	var buf bytes.Buffer
	var err error
	n := len(data.Pixels)
	if len(data.Int32Pixels) > 0 {
		n = len(data.Int32Pixels)
		err = binary.Write(&buf, binary.BigEndian, data.Int32Pixels)
	} else {
		err = binary.Write(&buf, binary.BigEndian, data.Pixels)
	}
	if err != nil {
		t.Fatalf("reference encode: %v", err)
	}
	buf.Write(make([]byte, padding(n*4)))
	return buf.Bytes()
}

func TestWriteImageDataMatchesBinaryWriteAcrossChunkBoundaries(t *testing.T) {
	const perChunk = writeChunkBytes / 4
	for _, n := range []int{1, 7, 719, 720, perChunk - 1, perChunk, perChunk + 1, 2*perChunk + 333} {
		floats := make([]float32, n)
		ints := make([]int32, n)
		for i := range floats {
			floats[i] = float32(i)*1.25 - 3
			ints[i] = int32(i*7919) - 1<<30
		}
		floats[0] = float32(math.NaN())
		ints[n-1] = math.MinInt32
		for name, data := range map[string]ImageData{
			"float32": {Width: n, Height: 1, Pixels: floats},
			"int32":   {Width: n, Height: 1, Int32Pixels: ints},
		} {
			var got bytes.Buffer
			bw := bufio.NewWriter(&got)
			if err := writeImageData(bw, data); err != nil {
				t.Fatalf("%s n=%d: %v", name, n, err)
			}
			if err := bw.Flush(); err != nil {
				t.Fatalf("%s n=%d flush: %v", name, n, err)
			}
			if !bytes.Equal(got.Bytes(), referenceImageBytes(t, data)) {
				t.Fatalf("%s n=%d: bytes differ from binary.Write encoding", name, n)
			}
			if got.Len()%2880 != 0 {
				t.Fatalf("%s n=%d: %d bytes is not a whole number of FITS blocks", name, n, got.Len())
			}
		}
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestWriteImageDataDoesNotCopyTheWholeImage(t *testing.T) {
	pixels := make([]float32, 8<<20) // 32 MiB of data
	bw := bufio.NewWriter(discardWriter{})
	allocs := testing.AllocsPerRun(3, func() {
		if err := writeImageData(bw, ImageData{Width: len(pixels), Height: 1, Pixels: pixels}); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 4 {
		t.Fatalf("%v allocations per write, want a fixed handful", allocs)
	}
	result := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = writeImageData(bw, ImageData{Width: len(pixels), Height: 1, Pixels: pixels})
		}
	})
	if got := result.AllocedBytesPerOp(); got > 2*writeChunkBytes {
		t.Fatalf("%d bytes allocated per write, want at most %d", got, 2*writeChunkBytes)
	}
}
