package main

import (
	"strings"
	"testing"

	"github.com/daaku/ensure"
)

func TestQRMatrix(t *testing.T) {
	want := []string{
		"#######..#.##.#######",
		"#.....#..###..#.....#",
		"#.###.#.##.##.#.###.#",
		"#.###.#..#.#..#.###.#",
		"#.###.#...#.#.#.###.#",
		"#.....#.....#.#.....#",
		"#######.#.#.#.#######",
		"........##.##........",
		"###.########.##...#..",
		".#####.###....#....##",
		".######.#...#...#####",
		"..##..........#....#.",
		"....#.##.##.#.#.#....",
		"........##.#.#.#..###",
		"#######.####.###..###",
		"#.....#.######.##....",
		"#.###.#.####.###...##",
		"#.###.#...#...##..##.",
		"#.###.#.###.#...#.#.#",
		"#.....#.##....#.#..#.",
		"#######.#.#.#.##...##",
	}
	m := qrMatrix("hello")
	ensure.DeepEqual(t, len(m), len(want))
	for y, row := range m {
		var got strings.Builder
		for _, dark := range row {
			if dark {
				got.WriteByte('#')
			} else {
				got.WriteByte('.')
			}
		}
		ensure.DeepEqual(t, got.String(), want[y])
	}
}

func TestQRSVG(t *testing.T) {
	node := qrSVG("hello")
	var b strings.Builder
	ensure.Nil(t, node.Render(&b))
	svg := b.String()
	ensure.StringContains(t, svg, `class="qr"`)
	ensure.StringContains(t, svg, `viewBox="0 0 29 29"`)
	ensure.StringContains(t, svg, `aria-label="QR code for link"`)
	ensure.StringContains(t, svg, `<path fill="#000"`)
}
