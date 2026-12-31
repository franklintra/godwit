// Package qr makes QR codes (ISO/IEC 18004): bytes, at error correction level
// M, in versions 1 to 20. That is what a link on a screen needs, and no more.
package qr

import (
	"errors"
	"image"
	"image/color"
)

// MaxBytes is the most Encode takes: version 20 at level M.
const MaxBytes = 666

// QuietZone is the light border a reader needs around a code, in modules.
const QuietZone = 4

// ErrTooLong is data over MaxBytes.
var ErrTooLong = errors.New("qr: too much data for one code")

// Code is a QR code: Size modules a side.
type Code struct {
	Size int
	dark []bool
}

// Dark is whether the module at column x and row y is dark; outside the code
// none is.
func (c Code) Dark(x, y int) bool {
	return x >= 0 && y >= 0 && x < c.Size && y < c.Size && c.dark[y*c.Size+x]
}

// Image is c in black on white, scale pixels a module, with its quiet zone.
func (c Code) Image(scale int) image.Image {
	n := (c.Size + 2*QuietZone) * scale
	img := image.NewPaletted(image.Rect(0, 0, n, n), color.Palette{color.White, color.Black})
	for y := range n {
		for x := range n {
			if c.Dark(x/scale-QuietZone, y/scale-QuietZone) {
				img.Pix[y*img.Stride+x] = 1
			}
		}
	}
	return img
}

// block is how level M splits a version's codewords: ec check codewords for
// each block, n1 blocks of k data codewords and n2 of k+1.
type block struct{ ec, n1, k, n2 int }

var blocks = [...]block{1: {10, 1, 16, 0}, {16, 1, 28, 0}, {26, 1, 44, 0}, {18, 2, 32, 0}, {24, 2, 43, 0}, {16, 4, 27, 0}, {18, 4, 31, 0},
	{22, 2, 38, 2}, {22, 3, 36, 2}, {26, 4, 43, 1}, {30, 1, 50, 4}, {22, 6, 36, 2}, {22, 8, 37, 1}, {24, 4, 40, 5}, {24, 5, 41, 5},
	{28, 7, 45, 3}, {28, 10, 46, 1}, {26, 9, 43, 4}, {26, 3, 44, 11}, {26, 3, 41, 13}}

// align are the centres of the alignment patterns, on both axes.
var align = [...][]int{1: nil, {6, 18}, {6, 22}, {6, 26}, {6, 30}, {6, 34}, {6, 22, 38}, {6, 24, 42}, {6, 26, 46}, {6, 28, 50}, {6, 30, 54},
	{6, 32, 58}, {6, 34, 62}, {6, 26, 46, 66}, {6, 26, 48, 70}, {6, 26, 50, 74}, {6, 30, 54, 78}, {6, 30, 56, 82}, {6, 30, 58, 86}, {6, 34, 62, 90}}

func (b block) data() int { return b.n1*b.k + b.n2*(b.k+1) }

// countBits is the length of the byte count in version v.
func countBits(v int) int {
	if v < 10 {
		return 8
	}
	return 16
}

// Encode is data as the smallest code that holds it.
func Encode(data []byte) (Code, error) {
	for v := 1; v < len(blocks); v++ {
		if 4+countBits(v)+8*len(data) <= 8*blocks[v].data() {
			return draw(v, codewords(v, data)), nil
		}
	}
	return Code{}, ErrTooLong
}

// codewords are version v's codewords for data, checks added and the blocks
// interleaved.
func codewords(v int, data []byte) []byte {
	b := blocks[v]
	var w bits
	w.add(0b0100, 4) // byte mode
	w.add(len(data), countBits(v))
	for _, d := range data {
		w.add(int(d), 8)
	}
	w.add(0, min(4, 8*b.data()-w.n)) // the terminator
	w.add(0, -w.n&7)
	for pad := 0xEC; len(w.b) < b.data(); pad ^= 0xEC ^ 0x11 {
		w.add(pad, 8)
	}

	gen := generator(b.ec)
	var parts, checks [][]byte
	for i, rest := 0, w.b; i < b.n1+b.n2; i++ {
		k := b.k
		if i >= b.n1 {
			k++
		}
		parts, checks = append(parts, rest[:k]), append(checks, remainder(rest[:k], gen))
		rest = rest[k:]
	}
	var out []byte
	for i := range b.k + 1 {
		for _, p := range parts {
			if i < len(p) {
				out = append(out, p[i])
			}
		}
	}
	for i := range b.ec {
		for _, c := range checks {
			out = append(out, c[i])
		}
	}
	return out
}

// bits is a string of bits, the highest first.
type bits struct {
	b []byte
	n int
}

func (w *bits) add(v, n int) {
	for i := n - 1; i >= 0; i-- {
		if w.n&7 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[w.n>>3] |= byte(v>>i&1) << (7 - w.n&7)
		w.n++
	}
}

// mul multiplies in GF(256) modulo x^8 + x^4 + x^3 + x^2 + 1.
func mul(a, b byte) byte {
	p := 0
	for i := 7; i >= 0; i-- {
		p = p<<1 ^ p>>7*0x11D
		p ^= int(b>>i&1) * int(a)
	}
	return byte(p)
}

// generator is the Reed-Solomon generator of n check codewords, without its
// leading 1.
func generator(n int) []byte {
	g := make([]byte, n)
	g[n-1] = 1
	root := byte(1)
	for range n {
		for i := range g {
			g[i] = mul(g[i], root)
			if i+1 < n {
				g[i] ^= g[i+1]
			}
		}
		root = mul(root, 2)
	}
	return g
}

// remainder are the check codewords of data.
func remainder(data, gen []byte) []byte {
	r := make([]byte, len(gen))
	for _, d := range data {
		f := d ^ r[0]
		copy(r, r[1:])
		r[len(r)-1] = 0
		for i, g := range gen {
			r[i] ^= mul(g, f)
		}
	}
	return r
}

// matrix is a code being drawn: fixed marks the modules no data goes to.
type matrix struct {
	n           int
	dark, fixed []bool
}

func (m *matrix) set(x, y int, dark bool) {
	m.dark[y*m.n+x], m.fixed[y*m.n+x] = dark, true
}

func draw(v int, words []byte) Code {
	m := newMatrix(v)
	m.place(words)
	best, low := 0, -1
	for mask := range 8 {
		m.mask(mask)
		m.format(mask)
		if p := m.penalty(); low < 0 || p < low {
			best, low = mask, p
		}
		m.mask(mask) // twice is not at all
	}
	m.mask(best)
	m.format(best)
	return Code{Size: m.n, dark: m.dark}
}

// newMatrix is version v's fixed patterns, room left for the format.
func newMatrix(v int) *matrix {
	n := 17 + 4*v
	m := &matrix{n: n, dark: make([]bool, n*n), fixed: make([]bool, n*n)}
	for i := range n { // timing
		m.set(6, i, i%2 == 0)
		m.set(i, 6, i%2 == 0)
	}
	for _, c := range [][2]int{{3, 3}, {n - 4, 3}, {3, n - 4}} { // finders and their light border
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				if x, y := c[0]+dx, c[1]+dy; x >= 0 && y >= 0 && x < n && y < n {
					d := max(dx, -dx, dy, -dy)
					m.set(x, y, d != 2 && d != 4)
				}
			}
		}
	}
	at := align[v]
	for i, cy := range at {
		for j, cx := range at {
			if last := len(at) - 1; i == 0 && (j == 0 || j == last) || i == last && j == 0 {
				continue // a finder is there
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					m.set(cx+dx, cy+dy, max(dx, -dx, dy, -dy) != 1)
				}
			}
		}
	}
	if v >= 7 { // the version, twice
		word := v<<12 | bch(v, 12, 0x1F25)
		for i := range 18 {
			on, a, b := word>>i&1 != 0, n-11+i%3, i/3
			m.set(a, b, on)
			m.set(b, a, on)
		}
	}
	m.format(0)
	return m
}

// bch is v shifted by n bits, modulo gen.
func bch(v, n, gen int) int {
	r := v
	for range n {
		r = r<<1 ^ (r>>(n-1))*gen
	}
	return r
}

// format writes the error correction level and the mask, twice, and the
// module that is always dark.
func (m *matrix) format(mask int) {
	const levelM = 0b00
	word := levelM<<3 | mask
	word = (word<<10 | bch(word, 10, 0x537)) ^ 0x5412
	on := func(i int) bool { return word>>i&1 != 0 }
	for i := range 6 {
		m.set(8, i, on(i))
	}
	m.set(8, 7, on(6))
	m.set(8, 8, on(7))
	m.set(7, 8, on(8))
	for i := 9; i < 15; i++ {
		m.set(14-i, 8, on(i))
	}
	for i := range 8 {
		m.set(m.n-1-i, 8, on(i))
	}
	for i := 8; i < 15; i++ {
		m.set(8, m.n-15+i, on(i))
	}
	m.set(8, m.n-8, true)
}

// place writes words in the free modules: two columns at a time from the
// right, up then down, the timing column skipped.
func (m *matrix) place(words []byte) {
	i := 0
	for right := m.n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for step := range m.n {
			y := step
			if (right+1)&2 == 0 {
				y = m.n - 1 - step
			}
			for x := right; x > right-2; x-- {
				if at := y*m.n + x; !m.fixed[at] && i < 8*len(words) {
					m.dark[at] = words[i>>3]>>(7-i&7)&1 != 0
					i++
				}
			}
		}
	}
}

// mask flips the free modules mask names.
func (m *matrix) mask(mask int) {
	for y := range m.n {
		for x := range m.n {
			var flip bool
			switch mask {
			case 0:
				flip = (x+y)%2 == 0
			case 1:
				flip = y%2 == 0
			case 2:
				flip = x%3 == 0
			case 3:
				flip = (x+y)%3 == 0
			case 4:
				flip = (x/3+y/2)%2 == 0
			case 5:
				flip = x*y%2+x*y%3 == 0
			case 6:
				flip = (x*y%2+x*y%3)%2 == 0
			case 7:
				flip = ((x+y)%2+x*y%3)%2 == 0
			}
			if at := y*m.n + x; flip && !m.fixed[at] {
				m.dark[at] = !m.dark[at]
			}
		}
	}
}

// penalty is how hard the code is to read, by the standard's four rules.
func (m *matrix) penalty() int {
	p, dark := 0, 0
	at := func(x, y int) bool { return m.dark[y*m.n+x] }
	for _, get := range []func(i, j int) bool{at, func(i, j int) bool { return at(j, i) }} { // rows, then columns
		for j := range m.n {
			run := 0
			for i := range m.n {
				if i > 0 && get(i, j) == get(i-1, j) {
					run++
				} else {
					run = 1
				}
				if run == 5 { // five in a row, then each more
					p += 3
				} else if run > 5 {
					p++
				}
				if i+7 <= m.n {
					p += 40 * finderLike(m.n, i, func(i int) bool { return get(i, j) })
				}
			}
		}
	}
	for y := range m.n {
		for x := range m.n {
			d := at(x, y)
			if d {
				dark++
			}
			if x+1 < m.n && y+1 < m.n && d == at(x+1, y) && d == at(x, y+1) && d == at(x+1, y+1) {
				p += 3
			}
		}
	}
	total := m.n * m.n
	off := max(dark*20-total*10, total*10-dark*20) // |dark% - 50%|, in twentieths of the total
	return p + off/total*10
}

// finderLike is on how many sides the seven modules from i, when they look
// like a finder's (1011101), have four light ones; past the edge is light.
func finderLike(n, i int, get func(int) bool) int {
	for k, want := range [7]bool{true, false, true, true, true, false, true} {
		if get(i+k) != want {
			return 0
		}
	}
	sides := 0
	for _, from := range [2]int{i - 4, i + 7} {
		light := true
		for k := max(from, 0); k < min(from+4, n); k++ {
			light = light && !get(k)
		}
		if light {
			sides++
		}
	}
	return sides
}
