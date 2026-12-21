// Package desktop captures and encodes a Windows computer's screen and sound for
// TrickCast's sessions.
package desktop

import "math"

const (
	upBy, downBy = 160, 147 // 44100 to 48000
	taps         = 32
)

var filter = func() (bank [upBy][taps]float64) {
	const cutoff = 0.93 // of 22.05 kHz
	for phase := range bank {
		sum := 0.0
		for i := range bank[phase] {
			x := float64(i-taps/2+1) - float64(phase)/upBy
			window := 0.42 + 0.5*math.Cos(math.Pi*x/(taps/2)) + 0.08*math.Cos(2*math.Pi*x/(taps/2))
			value := cutoff * window
			if x != 0 {
				value = math.Sin(math.Pi*cutoff*x) / (math.Pi * x) * window
			}
			if math.Abs(x) >= taps/2 {
				value = 0
			}
			bank[phase][i] = value
			sum += value
		}
		for i := range bank[phase] {
			bank[phase][i] /= sum
		}
	}
	return bank
}()

// resampler turns 44.1 kHz stereo into 48 kHz stereo, a block at a time.
type resampler struct {
	input []int16 // interleaved, from the oldest sample still needed
	phase int
}

func newResampler() *resampler { return &resampler{input: make([]int16, 2*(taps/2-1))} }

func (r *resampler) push(samples []int16) []int16 {
	r.input = append(r.input, samples...)
	out := make([]int16, 0, len(samples)*upBy/downBy+4)
	at := 0
	for at+taps <= len(r.input)/2 {
		for channel := 0; channel < 2; channel++ {
			sum := 0.0
			for i, weight := range filter[r.phase] {
				sum += weight * float64(r.input[2*(at+i)+channel])
			}
			out = append(out, int16(max(-32768, min(32767, math.Round(sum)))))
		}
		r.phase += downBy
		for r.phase >= upBy {
			r.phase -= upBy
			at++
		}
	}
	r.input = append(r.input[:0], r.input[2*at:]...)
	return out
}
