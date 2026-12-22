package vas

import (
	"math"
	"testing"
)

func TestNairaToKobo(t *testing.T) {
	for _, tc := range []struct {
		in   float64
		kobo int64
		ok   bool
	}{
		{100, 10000, true},
		{100.0, 10000, true},
		{10000, 1000000, true},
		{4615, 461500, true},
		{100.5, 0, false},
		{100.005, 0, false},
		{0, 0, false},
		{-100, 0, false},
		{math.NaN(), 0, false},
		{math.Inf(1), 0, false},
	} {
		kobo, ok := nairaToKobo(tc.in)
		if kobo != tc.kobo || ok != tc.ok {
			t.Errorf("nairaToKobo(%v) = %d, %t; want %d, %t", tc.in, kobo, ok, tc.kobo, tc.ok)
		}
	}
}
