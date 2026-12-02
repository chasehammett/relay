package bench

import (
	"math"
	"testing"
)

func TestWilsonAndMcNemar(t *testing.T) {
	lo, hi := Wilson(8, 10)
	if math.Abs(lo-0.4902) > 1e-3 || math.Abs(hi-0.9433) > 1e-3 {
		t.Errorf("wilson(8,10) = %.4f, %.4f", lo, hi)
	}
	if lo, hi := Wilson(0, 5); lo != 0 || hi < 0.43 || hi > 0.44 {
		t.Errorf("wilson(0,5) = %.4f, %.4f", lo, hi)
	}
	// 6 discordant pairs all one way: 2 * 0.5^6
	if p := McNemarExact(0, 6); math.Abs(p-0.03125) > 1e-9 {
		t.Errorf("mcnemar(0,6) = %v", p)
	}
	if p := McNemarExact(3, 3); p != 1 {
		t.Errorf("mcnemar(3,3) = %v", p)
	}
	if p := McNemarExact(1, 9); math.Abs(p-0.021484375) > 1e-9 {
		t.Errorf("mcnemar(1,9) = %v", p)
	}
}
