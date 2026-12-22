package vas

import "math"

// nairaToKobo converts a naira amount sent by the client (a JSON number such
// as 100, 100.0 or 100.00) to kobo. Every provider call below takes whole
// naira, so an amount with a kobo part (e.g. 100.50) is rejected rather than
// rounded. ok is false for zero, negative, non-finite or fractional amounts.
func nairaToKobo(naira float64) (kobo int64, ok bool) {
	if math.IsNaN(naira) || math.IsInf(naira, 0) || naira <= 0 || naira > 1e12 {
		return 0, false
	}
	k := math.Round(naira * 100)
	if math.Abs(naira*100-k) > 1e-6 {
		return 0, false // more than 2 decimal places
	}
	kobo = int64(k)
	if kobo%100 != 0 {
		return 0, false // providers are paid in whole naira
	}
	return kobo, true
}
