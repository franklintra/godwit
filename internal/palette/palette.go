// Package palette holds the Tailwind CSS colors Godwit draws with, copied
// verbatim from tailwindcss v4.1.14 theme.css (oklch lightness as 0–1).
// Only the colors in use are here; add more from the same file.
package palette

import (
	"math"

	s "github.com/egoist/mygo/style"
)

// OKLCH is a color as CSS's oklch(L C H): lightness 0–1, chroma, hue in degrees.
type OKLCH struct{ L, C, H float32 }

// Color is the color to draw, wide where the screen is.
func (o OKLCH) Color() s.Color { return s.Oklch(o.L, o.C, o.H) }

// Mid is the color halfway between a and b: each component averaged, the
// hue along the shorter arc. A gray (chroma 0) has no hue, so the mid takes
// the other's.
func Mid(a, b OKLCH) OKLCH {
	h := (a.H + b.H) / 2
	switch {
	case a.C == 0:
		h = b.H
	case b.C == 0:
		h = a.H
	case math.Abs(float64(a.H-b.H)) > 180:
		h = float32(math.Mod(float64(h)+180, 360))
	}
	return OKLCH{(a.L + b.L) / 2, (a.C + b.C) / 2, h}
}

var (
	White = OKLCH{1, 0, 0} // #fff
	Black = OKLCH{0, 0, 0} // #000
	// MacAlertGray is the gray macOS washes a window with under an alert, at 60%.
	MacAlertGray = OKLCH{0.7412, 0, 0} // #ababab
	// MacMaterial and MacMaterialDark are the grays of macOS's menu material,
	// light and dark, which the design's popovers and toasts are tinted with.
	MacMaterial     = OKLCH{0.9731, 0, 0} // #f6f6f6
	MacMaterialDark = OKLCH{0.2768, 0, 0} // #282828

	Neutral50  = OKLCH{0.985, 0, 0}
	Neutral100 = OKLCH{0.97, 0, 0}
	Neutral200 = OKLCH{0.922, 0, 0}
	Neutral300 = OKLCH{0.87, 0, 0}
	Neutral400 = OKLCH{0.708, 0, 0}
	Neutral500 = OKLCH{0.556, 0, 0}
	Neutral600 = OKLCH{0.439, 0, 0}
	Neutral700 = OKLCH{0.371, 0, 0}
	Neutral800 = OKLCH{0.269, 0, 0}
	Neutral900 = OKLCH{0.205, 0, 0}
	Neutral950 = OKLCH{0.145, 0, 0}

	Green50  = OKLCH{0.982, 0.018, 155.826}
	Green100 = OKLCH{0.962, 0.044, 156.743}
	Green200 = OKLCH{0.925, 0.084, 155.995}
	Green600 = OKLCH{0.627, 0.194, 149.214}
	Green700 = OKLCH{0.527, 0.154, 150.069}
	Green800 = OKLCH{0.448, 0.119, 151.328}
	Green300 = OKLCH{0.871, 0.15, 154.449}
	Green950 = OKLCH{0.266, 0.065, 152.934}

	Amber50  = OKLCH{0.987, 0.022, 95.277}
	Amber300 = OKLCH{0.879, 0.169, 91.605}
	Amber500 = OKLCH{0.769, 0.188, 70.08}
	Amber800 = OKLCH{0.473, 0.137, 46.201}
	Amber950 = OKLCH{0.279, 0.077, 45.635}

	Yellow200 = OKLCH{0.945, 0.129, 101.54}
	Yellow100 = OKLCH{0.973, 0.071, 103.193}
	Yellow900 = OKLCH{0.421, 0.095, 57.708}

	Blue500 = OKLCH{0.623, 0.214, 259.815}

	Red50  = OKLCH{0.971, 0.013, 17.38}
	Red200 = OKLCH{0.885, 0.062, 18.334}
	Red600 = OKLCH{0.577, 0.245, 27.325}
	Red700 = OKLCH{0.505, 0.213, 27.518}
	Red300 = OKLCH{0.808, 0.114, 19.571}
	Red800 = OKLCH{0.444, 0.177, 26.899}
	Red950 = OKLCH{0.258, 0.092, 26.042}

	Red100 = OKLCH{0.936, 0.032, 17.717}
	Red500 = OKLCH{0.637, 0.237, 25.331}

	Orange100 = OKLCH{0.954, 0.038, 75.164}
	Orange200 = OKLCH{0.901, 0.076, 70.697}
	Orange300 = OKLCH{0.837, 0.128, 66.29}
	Orange500 = OKLCH{0.705, 0.213, 47.604}
	Orange700 = OKLCH{0.553, 0.195, 38.402}
	Orange800 = OKLCH{0.47, 0.157, 37.304}
	Orange950 = OKLCH{0.266, 0.079, 36.259}

	Amber100 = OKLCH{0.962, 0.059, 95.617}
	Amber200 = OKLCH{0.924, 0.12, 95.746}
	Amber700 = OKLCH{0.555, 0.163, 48.998}

	Green500 = OKLCH{0.723, 0.219, 149.579}

	Blue100 = OKLCH{0.932, 0.032, 255.585}
	Blue200 = OKLCH{0.882, 0.059, 254.128}
	Blue300 = OKLCH{0.809, 0.105, 251.813}
	Blue700 = OKLCH{0.488, 0.243, 264.376}
	Blue800 = OKLCH{0.424, 0.199, 265.638}
	Blue950 = OKLCH{0.282, 0.091, 267.935}

	Violet100 = OKLCH{0.943, 0.029, 294.588}
	Violet200 = OKLCH{0.894, 0.057, 293.283}
	Violet300 = OKLCH{0.811, 0.111, 293.571}
	Violet500 = OKLCH{0.606, 0.25, 292.717}
	Violet700 = OKLCH{0.491, 0.27, 292.581}
	Violet800 = OKLCH{0.432, 0.232, 292.759}
	Violet950 = OKLCH{0.283, 0.141, 291.089}

	Pink100 = OKLCH{0.948, 0.028, 342.258}
	Pink200 = OKLCH{0.899, 0.061, 343.231}
	Pink300 = OKLCH{0.823, 0.12, 346.018}
	Pink500 = OKLCH{0.656, 0.241, 354.308}
	Pink700 = OKLCH{0.525, 0.223, 3.958}
	Pink800 = OKLCH{0.459, 0.187, 3.815}
	Pink950 = OKLCH{0.284, 0.109, 3.907}

	Yellow300 = OKLCH{0.905, 0.182, 98.111}
	Yellow500 = OKLCH{0.795, 0.184, 86.047}
	Yellow700 = OKLCH{0.554, 0.135, 66.442}
	Yellow800 = OKLCH{0.476, 0.114, 61.907}
	Yellow950 = OKLCH{0.286, 0.066, 53.813}

	Lime100 = OKLCH{0.967, 0.067, 122.328}
	Lime200 = OKLCH{0.938, 0.127, 124.321}
	Lime300 = OKLCH{0.897, 0.196, 126.665}
	Lime500 = OKLCH{0.768, 0.233, 130.85}
	Lime700 = OKLCH{0.532, 0.157, 131.589}
	Lime800 = OKLCH{0.453, 0.124, 130.933}
	Lime950 = OKLCH{0.274, 0.072, 132.109}

	Teal100 = OKLCH{0.953, 0.051, 180.801}
	Teal200 = OKLCH{0.91, 0.096, 180.426}
	Teal300 = OKLCH{0.855, 0.138, 181.071}
	Teal500 = OKLCH{0.704, 0.14, 182.503}
	Teal700 = OKLCH{0.511, 0.096, 186.391}
	Teal800 = OKLCH{0.437, 0.078, 188.216}
	Teal950 = OKLCH{0.277, 0.046, 192.524}

	Sky100 = OKLCH{0.951, 0.026, 236.824}
	Sky200 = OKLCH{0.901, 0.058, 230.902}
	Sky300 = OKLCH{0.828, 0.111, 230.318}
	Sky500 = OKLCH{0.685, 0.169, 237.323}
	Sky700 = OKLCH{0.5, 0.134, 242.749}
	Sky800 = OKLCH{0.443, 0.11, 240.79}
	Sky950 = OKLCH{0.293, 0.066, 243.157}

	Emerald100 = OKLCH{0.95, 0.052, 163.051}
	Emerald200 = OKLCH{0.905, 0.093, 164.15}
	Emerald300 = OKLCH{0.845, 0.143, 164.978}
	Emerald500 = OKLCH{0.696, 0.17, 162.48}
	Emerald700 = OKLCH{0.508, 0.118, 165.612}
	Emerald800 = OKLCH{0.432, 0.095, 166.913}
	Emerald950 = OKLCH{0.262, 0.051, 172.552}

	Cyan100 = OKLCH{0.956, 0.045, 203.388}
	Cyan200 = OKLCH{0.917, 0.08, 205.041}
	Cyan300 = OKLCH{0.865, 0.127, 207.078}
	Cyan500 = OKLCH{0.715, 0.143, 215.221}
	Cyan700 = OKLCH{0.52, 0.105, 223.128}
	Cyan800 = OKLCH{0.45, 0.085, 224.283}
	Cyan950 = OKLCH{0.302, 0.056, 229.695}

	Indigo100 = OKLCH{0.93, 0.034, 272.788}
	Indigo200 = OKLCH{0.87, 0.065, 274.039}
	Indigo300 = OKLCH{0.785, 0.115, 274.713}
	Indigo500 = OKLCH{0.585, 0.233, 277.117}
	Indigo700 = OKLCH{0.457, 0.24, 277.023}
	Indigo800 = OKLCH{0.398, 0.195, 277.366}
	Indigo950 = OKLCH{0.257, 0.09, 281.288}

	Fuchsia100 = OKLCH{0.952, 0.037, 318.852}
	Fuchsia200 = OKLCH{0.903, 0.076, 319.62}
	Fuchsia300 = OKLCH{0.833, 0.145, 321.434}
	Fuchsia500 = OKLCH{0.667, 0.295, 322.15}
	Fuchsia700 = OKLCH{0.518, 0.253, 323.949}
	Fuchsia800 = OKLCH{0.452, 0.211, 324.591}
	Fuchsia950 = OKLCH{0.293, 0.136, 325.661}
)
