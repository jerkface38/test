package main

// Background noise reduction for the microphone: learns the steady noise (fan, hiss, hum)
// from the quietest moments of the last seconds and turns down the pitches where there is
// little else. It adds 21 ms of delay, far below what can be noticed against the picture.

import (
	"math"
	"math/cmplx"
)

const (
	dnN    = 1024
	dnHop  = dnN / 2
	dnBins = dnN/2 + 1
	dnBias = 2.6 // the quietest moment lies this far below the average noise
)

type denoiser struct {
	win    [dnN]float64
	in     [2][]float32
	tail   [2][dnHop]float64
	out    []float32 // stereo, ready
	power  [dnBins]float64
	low    [dnBins]float64 // smallest power in this stretch
	noise  [dnBins]float64
	gain   [dnBins]float64
	frames int
}

func newDenoiser() *denoiser {
	d := &denoiser{}
	for i := range d.win {
		d.win[i] = math.Sin(math.Pi * (float64(i) + 0.5) / dnN)
	}
	for i := range d.gain {
		d.gain[i], d.low[i] = 1, math.Inf(1)
	}
	d.in[0], d.in[1] = make([]float32, dnHop), make([]float32, dnHop)
	d.out = make([]float32, dnHop*2)
	return d
}

// process cleans stereo samples in place (what comes out is 21 ms older).
func (d *denoiser) process(x []float32) {
	for i := 0; i < len(x); i += 2 {
		d.in[0], d.in[1] = append(d.in[0], x[i]), append(d.in[1], x[i+1])
	}
	for len(d.in[0]) >= dnN {
		d.frame()
	}
	n := copy(x, d.out)
	for i := n; i < len(x); i++ {
		x[i] = 0
	}
	d.out = append(d.out[:0], d.out[n:]...)
}

func (d *denoiser) frame() {
	z := make([]complex128, dnN) // left as the real part, right as the imaginary part
	for i := range z {
		z[i] = complex(float64(d.in[0][i])*d.win[i], float64(d.in[1][i])*d.win[i])
	}
	fft(z, false)
	d.frames++
	for k := 0; k < dnBins; k++ {
		m := (dnN - k) % dnN
		p := (real(z[k])*real(z[k]) + imag(z[k])*imag(z[k]) + real(z[m])*real(z[m]) + imag(z[m])*imag(z[m])) / 2
		if d.frames == 1 {
			d.power[k] = p
		}
		d.power[k] = 0.85*d.power[k] + 0.15*p
		d.low[k] = math.Min(d.low[k], d.power[k])
		if d.frames < 60 { // still learning: the first half second
			d.noise[k] = d.low[k] * dnBias
		}
		g := 1 - 4*d.noise[k]/(p+1e-12)
		if s := 1 - 1.8*d.noise[k]/(d.power[k]+1e-12); s > g {
			g = s
		}
		g = math.Max(0.12, math.Min(1, g))
		if g > d.gain[k] {
			d.gain[k] += (g - d.gain[k]) * 0.7 // speech comes in quickly …
		} else {
			d.gain[k] += (g - d.gain[k]) * 0.25 // … and fades softly
		}
	}
	if d.frames%140 == 0 { // every 1.5 s take over the new floor
		for k := range d.low {
			d.noise[k] = 0.5*d.noise[k] + 0.5*dnBias*d.low[k]
			d.low[k] = d.power[k]
		}
	}
	for k := 0; k < dnBins; k++ {
		g := complex(d.gain[k], 0)
		z[k] *= g
		if m := dnN - k; k > 0 && m != k {
			z[m] *= g
		}
	}
	fft(z, true)
	for i := 0; i < dnHop; i++ {
		d.out = append(d.out, float32(d.tail[0][i]+real(z[i])*d.win[i]), float32(d.tail[1][i]+imag(z[i])*d.win[i]))
		d.tail[0][i], d.tail[1][i] = real(z[i+dnHop])*d.win[i+dnHop], imag(z[i+dnHop])*d.win[i+dnHop]
	}
	for c := range d.in {
		d.in[c] = append(d.in[c][:0], d.in[c][dnHop:]...)
	}
}

func fft(a []complex128, inverse bool) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for l := 2; l <= n; l <<= 1 {
		ang := -2 * math.Pi / float64(l)
		if inverse {
			ang = -ang
		}
		step := cmplx.Rect(1, ang)
		for i := 0; i < n; i += l {
			w := complex(1, 0)
			for k := 0; k < l/2; k++ {
				u, v := a[i+k], a[i+k+l/2]*w
				a[i+k], a[i+k+l/2] = u+v, u-v
				w *= step
			}
		}
	}
	if inverse {
		for i := range a {
			a[i] /= complex(float64(n), 0)
		}
	}
}
