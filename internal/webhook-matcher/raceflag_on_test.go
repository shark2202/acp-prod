//go:build race

package webhookmatcher

// raceDetectorEnabled lets latency assertions in tests relax under -race, which
// adds large per-operation overhead and makes wall-clock bounds meaningless.
const raceDetectorEnabled = true
