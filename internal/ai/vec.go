package ai

import "math"

// Quantize turns a (unit-length) vector into int8 values with one scale, so
// that value ≈ q*scale. A zero vector gets scale 0.
func Quantize(v []float32) (scale float32, q []int8) {
	var maxAbs float32
	for _, x := range v {
		if a := float32(math.Abs(float64(x))); a > maxAbs {
			maxAbs = a
		}
	}
	q = make([]int8, len(v))
	if maxAbs == 0 {
		return 0, q
	}
	scale = maxAbs / 127
	for i, x := range v {
		q[i] = int8(math.Round(float64(x / scale)))
	}
	return scale, q
}

// Dot is the dot product of two quantized vectors; for unit vectors it is
// their cosine similarity. Extra elements of the longer vector are ignored.
func Dot(aScale float32, a []int8, bScale float32, b []int8) float32 {
	n := min(len(a), len(b))
	var sum int32
	for i := range n {
		sum += int32(a[i]) * int32(b[i])
	}
	return float32(sum) * aScale * bScale
}
