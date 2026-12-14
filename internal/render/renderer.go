package render

import (
	"math"

	"gofitsv3/internal/parallel"
	"gofitsv3/internal/stretch"
)

func ComposeRGB(r, g, b []float32, width, height int, modeR, modeG, modeB stretch.Mode) []byte {
	buf := NewRGBABuffer(width, height)
	if buf == nil {
		return nil
	}
	FillChannel(buf, 0, r)
	FillChannel(buf, 1, g)
	FillChannel(buf, 2, b)
	return buf
}

// NewRGBABuffer returns an opaque black RGBA buffer for a width x height
// image, or nil when the size is invalid or overflows.
func NewRGBABuffer(width, height int) []byte {
	if width <= 0 || height <= 0 || width > int(^uint(0)>>1)/height {
		return nil
	}
	total := width * height
	if total > int(^uint(0)>>1)/4 {
		return nil
	}
	buf := make([]byte, total*4)
	parallel.Range(total, func(start, end int) {
		for i := start; i < end; i++ {
			buf[i*4+3] = 255
		}
	})
	return buf
}

// FillChannel writes one stretched channel (values in [0,1]) into byte slot
// 0 (red), 1 (green) or 2 (blue) of an RGBA buffer. Pixels beyond the end of
// the channel are written as 0. Filling the buffer one channel at a time lets
// the caller release each stretched plane before producing the next.
func FillChannel(buf []byte, slot int, pixels []float32) {
	parallel.Range(len(buf)/4, func(start, end int) {
		for i := start; i < end; i++ {
			buf[i*4+slot] = toByte(apply(pixels, i))
		}
	})
}

func apply(arr []float32, idx int) float32 {
	if idx < 0 || idx >= len(arr) {
		return 0
	}
	v := arr[idx]
	if math.IsNaN(float64(v)) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func toByte(v float32) byte {
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	return byte(v * 255)
}
