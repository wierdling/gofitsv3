package processing

import "math"

// FillSmallNaNHoles replaces every 8-connected group of non-finite pixels
// that holds at most maxGroup pixels with values grown in from its finite
// neighbours, and returns the number of pixels filled. Larger groups, such as
// a mosaic's uncovered border or a chip gap, stay non-finite. maxGroup <= 0
// disables the fill.
func FillSmallNaNHoles(pix []float32, width, height, maxGroup int) int {
	return FillSmallNaNHolesBand(pix, width, height, maxGroup, false, false)
}

// FillSmallNaNHolesBand is FillSmallNaNHoles for a band of rows cut from a
// taller image. openTop and openBottom mark band edges that are not image
// edges: a group touching such an edge may continue outside the band, so it
// is left alone. A caller that streams an image in bands must give each band
// maxGroup+1 rows of context above and below the rows it keeps; every group
// of at most maxGroup pixels with a pixel in the kept rows is then fully
// inside the band, together with the neighbours its fill reads, and is filled
// the same way by every band that sees it.
func FillSmallNaNHolesBand(pix []float32, width, height, maxGroup int, openTop, openBottom bool) int {
	n := width * height
	if maxGroup <= 0 || width <= 0 || height <= 0 || len(pix) < n {
		return 0
	}
	seen := make([]bool, n)
	var stack, group []int
	filled := 0
	for start := 0; start < n; start++ {
		if seen[start] || isFinite32(pix[start]) {
			continue
		}
		seen[start] = true
		stack, group = append(stack[:0], start), group[:0]
		size, open := 0, false
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			size++
			if size <= maxGroup {
				group = append(group, i)
			}
			x, y := i%width, i/width
			if (openTop && y == 0) || (openBottom && y == height-1) {
				open = true
			}
			for dy := -1; dy <= 1; dy++ {
				ny := y + dy
				if ny < 0 || ny >= height {
					continue
				}
				for dx := -1; dx <= 1; dx++ {
					nx := x + dx
					if nx < 0 || nx >= width {
						continue
					}
					j := ny*width + nx
					if !seen[j] && !isFinite32(pix[j]) {
						seen[j] = true
						stack = append(stack, j)
					}
				}
			}
		}
		if open || size > maxGroup {
			continue
		}
		filled += fillHoleGroup(pix, width, height, group)
	}
	return filled
}

// fillHoleGroup grows finite values into one hole from its rim inwards. Each
// pass sets every hole pixel that touches a finite pixel to the mean of its
// finite 8-neighbours; values set in a pass are only read by later passes, so
// the result does not depend on the order the group was found in.
func fillHoleGroup(pix []float32, width, height int, group []int) int {
	pending := append([]int(nil), group...)
	var ready []int
	var values []float32
	filled := 0
	for len(pending) > 0 {
		ready, values = ready[:0], values[:0]
		next := pending[:0]
		for _, i := range pending {
			x, y := i%width, i/width
			var sum float64
			count := 0
			for dy := -1; dy <= 1; dy++ {
				ny := y + dy
				if ny < 0 || ny >= height {
					continue
				}
				for dx := -1; dx <= 1; dx++ {
					nx := x + dx
					if (dx == 0 && dy == 0) || nx < 0 || nx >= width {
						continue
					}
					if v := pix[ny*width+nx]; isFinite32(v) {
						sum += float64(v)
						count++
					}
				}
			}
			if count == 0 {
				next = append(next, i)
				continue
			}
			ready = append(ready, i)
			values = append(values, float32(sum/float64(count)))
		}
		if len(ready) == 0 {
			break
		}
		for k, i := range ready {
			pix[i] = values[k]
		}
		filled += len(ready)
		pending = next
	}
	return filled
}

func isFinite32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}
