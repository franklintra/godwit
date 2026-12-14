package imagefetch

import (
	"encoding/binary"
	"fmt"
)

// GIFPixels checks block structure and bounds all frame allocations before a
// caller uses gif.DecodeAll. Compressed pixels are checked by that decoder.
func GIFPixels(data []byte) (int64, error) {
	bad := func() (int64, error) { return 0, ErrFormat }
	if len(data) < 13 || (string(data[:6]) != "GIF87a" && string(data[:6]) != "GIF89a") {
		return bad()
	}
	w, h := int(binary.LittleEndian.Uint16(data[6:8])), int(binary.LittleEndian.Uint16(data[8:10]))
	if w == 0 || h == 0 || int64(w)*int64(h) > MaxPixels {
		return 0, ErrPixels
	}
	pos := 13
	if data[10]&0x80 != 0 {
		pos += 3 * (1 << ((data[10] & 7) + 1))
	}
	if pos > len(data) {
		return bad()
	}
	blocks := func() bool {
		for {
			if pos >= len(data) {
				return false
			}
			n := int(data[pos])
			pos++
			if n == 0 {
				return true
			}
			if n > len(data)-pos {
				return false
			}
			pos += n
		}
	}
	frames := 0
	var pixels int64
	for pos < len(data) {
		tag := data[pos]
		pos++
		switch tag {
		case 0x3b:
			if frames == 0 || pos != len(data) {
				return bad()
			}
			return pixels, nil
		case 0x21:
			if pos >= len(data) {
				return bad()
			}
			pos++ // extension label; all extensions use sub-blocks
			if !blocks() {
				return bad()
			}
		case 0x2c:
			if len(data)-pos < 9 {
				return bad()
			}
			x := int(binary.LittleEndian.Uint16(data[pos : pos+2]))
			y := int(binary.LittleEndian.Uint16(data[pos+2 : pos+4]))
			fw := int(binary.LittleEndian.Uint16(data[pos+4 : pos+6]))
			fh := int(binary.LittleEndian.Uint16(data[pos+6 : pos+8]))
			flags := data[pos+8]
			pos += 9
			if fw == 0 || fh == 0 || x+fw > w || y+fh > h {
				return bad()
			}
			px := int64(fw) * int64(fh)
			frames++
			pixels += px
			if frames > MaxImages {
				return 0, ErrTooMany
			}
			if px > MaxPixels || pixels > MaxTotalPixels {
				return 0, ErrPixels
			}
			if flags&0x80 != 0 {
				pos += 3 * (1 << ((flags & 7) + 1))
			}
			if pos >= len(data) {
				return bad()
			}
			pos++ // LZW minimum code size
			if !blocks() {
				return bad()
			}
		default:
			return 0, fmt.Errorf("%w: invalid GIF block", ErrFormat)
		}
	}
	return bad()
}
