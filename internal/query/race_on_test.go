//go:build race

package query_test

// raceEnabled is true when built with the race detector, which slows queries too much for timing checks.
const raceEnabled = true
