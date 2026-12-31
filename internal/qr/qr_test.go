package qr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// text shows a code as # and . rows.
func (m *matrix) text(dark, light byte, sep string) string {
	var b strings.Builder
	for i, d := range m.dark {
		if i > 0 && i%m.n == 0 {
			b.WriteString(sep)
		}
		if d {
			b.WriteByte(dark)
		} else {
			b.WriteByte(light)
		}
	}
	return b.String()
}

func drawn(v, mask int, data []byte) *matrix {
	m := newMatrix(v)
	m.place(codewords(v, data))
	m.mask(mask)
	m.format(mask)
	return m
}

// The code qrcodegen 1.8 (Project Nayuki) makes of "godwit" (version 1-M, mask 3).
const known = `
#######.#.###.#######
#.....#.###.#.#.....#
#.###.#...#.#.#.###.#
#.###.#.##.##.#.###.#
#.###.#.......#.###.#
#.....#.......#.....#
#######.#.#.#.#######
........#............
#.##.###..#...#..#.##
..##....##..#..#.#..#
###...##.##.#####.###
#..#......#.##...#..#
..#...#..#.#.#..#..#.
........#....#.......
#######.#.#..##.#....
#.....#.########.##.#
#.###.#..###..##..###
#.###.#.###..#.#.#.#.
#.###.#.####.#...#...
#.....#....##.##....#
#######.#.###.....#..
`

func TestKnownCode(t *testing.T) {
	if got := drawn(1, 3, []byte("godwit")).text('#', '.', "\n"); got != strings.TrimSpace(known) {
		t.Errorf("got\n%s", got)
	}
}

// capacity is how many bytes each version holds at level M (ISO 18004, table 7).
var capacity = [...]int{1: 14, 26, 42, 62, 84, 106, 122, 152, 180, 213, 251, 287, 331, 362, 412, 450, 504, 560, 624, 666}

func filled(n int) []byte {
	return []byte(strings.Repeat("godwit://setup?v=1&h=192.168.1.20&k=", 30)[:n])
}

// testdata/qrcodegen.txt has codes qrcodegen 1.8 (Project Nayuki) makes of
// filled: the version, the mask, the bytes, and the SHA-256 of the modules, as
// 0 and 1. Every mask of a full code of each version, and one with padding.
func TestEveryVersionAndMask(t *testing.T) {
	b, err := os.ReadFile("testdata/qrcodegen.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 20*9 {
		t.Fatalf("%d codes", len(lines))
	}
	for _, line := range lines {
		var v, mask, n int
		var want string
		if _, err := fmt.Sscan(line, &v, &mask, &n, &want); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(drawn(v, mask, filled(n)).text('1', '0', "")))
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("version %d mask %d, %d bytes: differs", v, mask, n)
		}
	}
}

// Encode draws one of the eight codes checked above.
func TestEncodeMasks(t *testing.T) {
	for v := 1; v <= 20; v++ {
		c, err := Encode(filled(capacity[v]))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc([]int{0, 1, 2, 3, 4, 5, 6, 7}, func(mask int) bool { return slices.Equal(drawn(v, mask, filled(capacity[v])).dark, c.dark) }) {
			t.Errorf("version %d: no mask's code", v)
		}
	}
}

func TestEncodePicksTheSmallest(t *testing.T) {
	for v := 1; v <= 20; v++ {
		for _, n := range []int{capacity[v-1] + 1, capacity[v]} {
			c, err := Encode(filled(n))
			if err != nil || c.Size != 17+4*v {
				t.Errorf("%d bytes: %d modules, %v; want version %d", n, c.Size, err, v)
			}
		}
	}
	if _, err := Encode(filled(MaxBytes + 1)); !errors.Is(err, ErrTooLong) {
		t.Errorf("over the most: %v", err)
	}
	c, err := Encode(nil)
	if err != nil || c.Size != 21 || c.Dark(-1, 0) || c.Dark(21, 0) || !c.Dark(0, 0) {
		t.Errorf("empty: %v %v", c, err)
	}
}

func TestImage(t *testing.T) {
	c, err := Encode([]byte("godwit"))
	if err != nil {
		t.Fatal(err)
	}
	img := c.Image(3)
	if got := img.Bounds().Dx(); got != 3*(21+8) {
		t.Errorf("%d pixels", got)
	}
	dark := func(x, y int) bool { r, _, _, _ := img.At(x, y).RGBA(); return r == 0 }
	if dark(11, 11) || !dark(12, 12) || !dark(14, 14) || dark(15, 15) {
		t.Error("the quiet zone, then the finder's corner")
	}
}
