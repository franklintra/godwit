//go:build race

package core

// raceEnabled: timing tests skip under the race detector, which slows every
// map and channel operation.
const raceEnabled = true
