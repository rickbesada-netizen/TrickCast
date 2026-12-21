package desktop

import (
	"math"
	"testing"
)

func TestResamplerKeepsATone(t *testing.T) {
	for _, hz := range []float64{440, 5000, 15000} {
		r := newResampler()
		var out []int16
		for block := 0; block < 100; block++ {
			in := make([]int16, 882)
			for i := 0; i < 441; i++ {
				v := int16(10000 * math.Sin(2*math.Pi*hz*float64(block*441+i)/44100))
				in[2*i], in[2*i+1] = v, -v
			}
			out = append(out, r.push(in)...)
		}
		if n := len(out) / 2; n < 47900 || n > 48000 {
			t.Fatalf("one second became %d samples", n)
		}
		worst := 0.0
		for i := 1000; i < len(out)/2-100; i++ {
			want := 10000 * math.Sin(2*math.Pi*hz*float64(i)/48000)
			worst = max(worst, math.Abs(float64(out[2*i])-want), math.Abs(float64(out[2*i+1])+want))
		}
		if worst > 60 {
			t.Errorf("%.0f Hz is off by up to %.0f in 10000", hz, worst)
		}
	}
}
