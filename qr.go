package main

import (
	"fmt"
	"strconv"
	"strings"

	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

// qrVersion is one symbol version at error correction level L: the error
// correction codewords per block and the data codewords of each block.
type qrVersion struct {
	ec   int
	data []int
}

var qrVersions = [...]qrVersion{
	{},                                                            // 0
	{7, []int{19}},                                                // 1
	{10, []int{34}},                                               // 2
	{15, []int{55}},                                               // 3
	{20, []int{80}},                                               // 4
	{26, []int{108}},                                              // 5
	{18, []int{68, 68}},                                           // 6
	{20, []int{78, 78}},                                           // 7
	{24, []int{97, 97}},                                           // 8
	{30, []int{116, 116}},                                         // 9
	{18, []int{68, 68, 69, 69}},                                   // 10
	{20, []int{81, 81, 81, 81}},                                   // 11
	{24, []int{92, 92, 93, 93}},                                   // 12
	{26, []int{107, 107, 107, 107}},                               // 13
	{30, []int{115, 115, 115, 116}},                               // 14
	{22, []int{87, 87, 87, 87, 87, 88}},                           // 15
	{24, []int{98, 98, 98, 98, 98, 99}},                           // 16
	{28, []int{107, 108, 108, 108, 108, 108}},                     // 17
	{30, []int{120, 120, 120, 120, 120, 121}},                     // 18
	{28, []int{113, 113, 113, 114, 114, 114, 114}},                // 19
	{28, []int{107, 107, 107, 108, 108, 108, 108, 108}},           // 20
	{28, []int{116, 116, 116, 116, 117, 117, 117, 117}},           // 21
	{28, []int{111, 111, 112, 112, 112, 112, 112, 112, 112}},      // 22
	{30, []int{121, 121, 121, 121, 122, 122, 122, 122, 122}},      // 23
	{30, []int{117, 117, 117, 117, 117, 117, 118, 118, 118, 118}}, // 24
	{26, []int{106, 106, 106, 106, 106, 106, 106, 106, 107, 107, 107, 107}},                                                                  // 25
	{28, []int{114, 114, 114, 114, 114, 114, 114, 114, 114, 114, 115, 115}},                                                                  // 26
	{30, []int{122, 122, 122, 122, 122, 122, 122, 122, 123, 123, 123, 123}},                                                                  // 27
	{30, []int{117, 117, 117, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118}},                                                             // 28
	{30, []int{116, 116, 116, 116, 116, 116, 116, 117, 117, 117, 117, 117, 117, 117}},                                                        // 29
	{30, []int{115, 115, 115, 115, 115, 116, 116, 116, 116, 116, 116, 116, 116, 116, 116}},                                                   // 30
	{30, []int{115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 116, 116, 116}},                                              // 31
	{30, []int{115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115}},                                         // 32
	{30, []int{115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 116}},                                    // 33
	{30, []int{115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 115, 116, 116, 116, 116, 116, 116}},                               // 34
	{30, []int{121, 121, 121, 121, 121, 121, 121, 121, 121, 121, 121, 121, 122, 122, 122, 122, 122, 122, 122}},                               // 35
	{30, []int{121, 121, 121, 121, 121, 121, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122}},                          // 36
	{30, []int{122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 122, 123, 123, 123, 123}},                     // 37
	{30, []int{122, 122, 122, 122, 123, 123, 123, 123, 123, 123, 123, 123, 123, 123, 123, 123, 123, 123, 123, 123, 123, 123}},                // 38
	{30, []int{117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 117, 118, 118, 118, 118}},      // 39
	{30, []int{118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 118, 119, 119, 119, 119, 119, 119}}, // 40
}

// alignmentCenters are the alignment pattern row/column positions per version.
var alignmentCenters = [][]int{
	{}, // 0
	{}, // 1
	{6, 18},
	{6, 22},
	{6, 26},
	{6, 30},
	{6, 34},
	{6, 22, 38},
	{6, 24, 42},
	{6, 26, 46},
	{6, 28, 50},
	{6, 30, 54},
	{6, 32, 58},
	{6, 34, 62},
	{6, 26, 46, 66},
	{6, 26, 48, 70},
	{6, 26, 50, 74},
	{6, 30, 54, 78},
	{6, 30, 56, 82},
	{6, 30, 58, 86},
	{6, 34, 62, 90},
	{6, 28, 50, 72, 94},
	{6, 26, 50, 74, 98},
	{6, 30, 54, 78, 102},
	{6, 28, 54, 80, 106},
	{6, 32, 58, 84, 110},
	{6, 30, 58, 86, 114},
	{6, 34, 62, 90, 118},
	{6, 26, 50, 74, 98, 122},
	{6, 30, 54, 78, 102, 126},
	{6, 26, 52, 78, 104, 130},
	{6, 30, 56, 82, 108, 134},
	{6, 34, 60, 86, 112, 138},
	{6, 30, 58, 86, 114, 142},
	{6, 34, 62, 90, 118, 146},
	{6, 30, 54, 78, 102, 126, 150},
	{6, 24, 50, 76, 102, 128, 154},
	{6, 28, 54, 80, 106, 132, 158},
	{6, 32, 58, 84, 110, 136, 162},
	{6, 26, 54, 82, 110, 138, 166},
	{6, 30, 58, 86, 114, 142, 170},
}

// qrMatrix encodes text as a QR code in byte mode, error correction level L
// and mask 0. The result is [y][x], true for dark modules.
func qrMatrix(text string) [][]bool {
	ver := 1
	for ; ver < len(qrVersions); ver++ {
		if 4+qrLenBits(ver)+8*len(text) <= 8*qrDataCodewords(ver) {
			break
		}
	}
	if ver >= len(qrVersions) {
		panic(fmt.Sprintf("text too long for a QR code: %d bytes", len(text)))
	}
	v := qrVersions[ver]
	cap := qrDataCodewords(ver)

	data := make([]byte, cap)
	bit := 0
	bit = qrPut(data, bit, 0b0100, 4)
	bit = qrPut(data, bit, len(text), qrLenBits(ver))
	for i := 0; i < len(text); i++ {
		bit = qrPut(data, bit, int(text[i]), 8)
	}
	bit = qrPut(data, bit, 0, min(4, cap*8-bit))
	for i, pad := (bit+7)/8, 0xEC; i < cap; i, pad = i+1, pad^0xEC^0x11 {
		data[i] = byte(pad)
	}

	// Split data into blocks, add error correction and interleave.
	blocks := make([][]byte, len(v.data))
	ecs := make([][]byte, len(v.data))
	off := 0
	maxData := 0
	for i, n := range v.data {
		blocks[i] = data[off : off+n]
		off += n
		ecs[i] = qrReedSolomon(blocks[i], v.ec)
		maxData = max(maxData, n)
	}
	var all []byte
	for i := 0; i < maxData; i++ {
		for _, b := range blocks {
			if i < len(b) {
				all = append(all, b[i])
			}
		}
	}
	for i := 0; i < v.ec; i++ {
		for _, b := range ecs {
			all = append(all, b[i])
		}
	}

	size := 17 + 4*ver
	m := make([][]bool, size)
	fn := make([][]bool, size)
	for y := range size {
		m[y] = make([]bool, size)
		fn[y] = make([]bool, size)
	}
	set := func(x, y int, dark bool) {
		m[y][x] = dark
		fn[y][x] = true
	}
	for i := range size {
		set(6, i, i%2 == 0)
		set(i, 6, i%2 == 0)
	}
	finder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := cx+dx, cy+dy
				if x < 0 || y < 0 || x >= size || y >= size {
					continue
				}
				d := max(abs(dx), abs(dy))
				set(x, y, d != 2 && d != 4)
			}
		}
	}
	finder(3, 3)
	finder(size-4, 3)
	finder(3, size-4)
	if ver > 1 {
		last := size - 7
		for _, cy := range alignmentCenters[ver] {
			for _, cx := range alignmentCenters[ver] {
				if (cx == 6 && cy == 6) || (cx == 6 && cy == last) || (cx == last && cy == 6) {
					continue
				}
				for dy := -2; dy <= 2; dy++ {
					for dx := -2; dx <= 2; dx++ {
						set(cx+dx, cy+dy, max(abs(dx), abs(dy)) != 1)
					}
				}
			}
		}
	}
	if ver >= 7 {
		bits := qrVersionBits(ver)
		for i := range 18 {
			dark := (bits>>i)&1 != 0
			set(i/3, size-11+i%3, dark)
			set(size-11+i%3, i/3, dark)
		}
	}

	// Format information: level L (01), mask 0.
	formatData := 1 << 3
	rem := formatData
	for range 10 {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := ((formatData << 10) | rem) ^ 0x5412
	for i := 0; i <= 5; i++ {
		set(8, i, (bits>>i)&1 != 0)
	}
	set(8, 7, (bits>>6)&1 != 0)
	set(8, 8, (bits>>7)&1 != 0)
	set(7, 8, (bits>>8)&1 != 0)
	for i := 9; i < 15; i++ {
		set(14-i, 8, (bits>>i)&1 != 0)
	}
	for i := range 8 {
		set(size-1-i, 8, (bits>>i)&1 != 0)
	}
	for i := 8; i < 15; i++ {
		set(8, size-15+i, (bits>>i)&1 != 0)
	}
	set(8, size-8, true)

	// Zigzag from the bottom right, two columns at a time.
	i := 0
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		up := (right+1)&2 == 0
		for row := range size {
			y := row
			if up {
				y = size - 1 - row
			}
			for j := range 2 {
				x := right - j
				if fn[y][x] {
					continue
				}
				dark := i < len(all)*8 && (all[i>>3]>>(7-(i&7)))&1 != 0
				m[y][x] = dark != ((x+y)%2 == 0)
				i++
			}
		}
	}
	return m
}

func qrDataCodewords(ver int) int {
	n := 0
	for _, d := range qrVersions[ver].data {
		n += d
	}
	return n
}

func qrLenBits(ver int) int {
	if ver <= 9 {
		return 8
	}
	return 16
}

func qrVersionBits(ver int) int {
	rem := ver << 12
	for i := 5; i >= 0; i-- {
		if rem&(1<<(i+12)) != 0 {
			rem ^= 0x1F25 << i
		}
	}
	return ver<<12 | rem
}

func qrPut(buf []byte, bit, val, n int) int {
	for i := n - 1; i >= 0; i, bit = i-1, bit+1 {
		if val&(1<<i) != 0 {
			buf[bit>>3] |= 0x80 >> (bit & 7)
		}
	}
	return bit
}

func qrMul(x, y int) int {
	z := 0
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= ((y >> i) & 1) * x
	}
	return z
}

func qrReedSolomon(data []byte, degree int) []byte {
	div := make([]int, degree)
	div[degree-1] = 1
	for i, root := 0, 1; i < degree; i, root = i+1, qrMul(root, 2) {
		for j := range degree {
			div[j] = qrMul(div[j], root)
			if j+1 < degree {
				div[j] ^= div[j+1]
			}
		}
	}
	r := make([]int, degree)
	for _, b := range data {
		f := int(b) ^ r[0]
		copy(r, r[1:])
		r[degree-1] = 0
		for j := range degree {
			r[j] ^= qrMul(div[j], f)
		}
	}
	out := make([]byte, degree)
	for j, v := range r {
		out[j] = byte(v)
	}
	return out
}

// qrSVG renders text as an inline SVG QR code with a quiet zone.
func qrSVG(text string) g.Node {
	m := qrMatrix(text)
	const quiet = 4
	n := len(m) + 2*quiet
	var path strings.Builder
	for y, row := range m {
		for x := 0; x < len(row); {
			if !row[x] {
				x++
				continue
			}
			start := x
			for x < len(row) && row[x] {
				x++
			}
			path.WriteString("M" + strconv.Itoa(start+quiet) + " " + strconv.Itoa(y+quiet) +
				"h" + strconv.Itoa(x-start) + "v1h-" + strconv.Itoa(x-start) + "z")
		}
	}
	viewBox := "0 0 " + strconv.Itoa(n) + " " + strconv.Itoa(n)
	return h.SVG(h.Class("qr"), g.Attr("viewBox", viewBox), g.Attr("role", "img"),
		g.Attr("aria-label", "QR code for link"), g.Attr("shape-rendering", "crispEdges"),
		g.El("rect", g.Attr("width", strconv.Itoa(n)), g.Attr("height", strconv.Itoa(n)),
			g.Attr("fill", "#fff")),
		g.El("path", g.Attr("fill", "#000"), g.Attr("d", path.String())))
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
