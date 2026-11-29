package main

import (
	"math"
	"testing"
)

// Simulates a magnetometer with a hard-iron offset and different per-axis gain, two full turns,
// and checks that after calibration Heading() tracks the true heading (up to a constant offset).
func TestCompassCalibration(t *testing.T) {
	c := &Compass{}
	offx, offy := 320.0, -150.0 // hard-iron offset
	gx, gy := 500.0, 380.0      // different gain (soft-iron)
	mag := func(hdg float64) [3]int {
		r := hdg * math.Pi / 180
		return [3]int{
			int(gx*math.Cos(r) + offx),
			int(gy*math.Sin(r) + offy),
			int(40), // nearly constant vertical axis
		}
	}
	mcu := func(hdg float64) int { return int(wrap360(hdg)) } // MCU heading = correct sign

	c.Start()
	for turn := 0; turn < 2; turn++ {
		for h := 0; h < 360; h += 3 {
			c.Add(mag(float64(h)), mcu(float64(h)))
		}
	}
	ok, msg := c.End()
	if !ok {
		t.Fatalf("calibration failed: %s", msg)
	}
	if c.cal.Ax == 2 || c.cal.Ay == 2 {
		t.Fatalf("wrong axes selected: %d/%d (axis 2 is vertical)", c.cal.Ax, c.cal.Ay)
	}

	// check accuracy: Heading() vs true heading, subtract the constant offset
	var ss, cc float64
	errs := []float64{}
	for h := 0; h < 360; h += 7 {
		c.mu.Lock()
		c.cur = [3]float64{float64(mag(float64(h))[0]), float64(mag(float64(h))[1]), 40}
		c.mu.Unlock()
		got, _ := c.Heading()
		e := wrap180(got - float64(h))
		errs = append(errs, e)
		ss += math.Sin(e * math.Pi / 180)
		cc += math.Cos(e * math.Pi / 180)
	}
	bias := math.Atan2(ss, cc) * 180 / math.Pi
	maxres := 0.0
	for _, e := range errs {
		r := math.Abs(wrap180(e - bias))
		if r > maxres {
			maxres = r
		}
	}
	if maxres > 5 {
		t.Fatalf("residual heading error too large after calibration: %.1f deg (bias %.1f deg)", maxres, bias)
	}
	t.Logf("axes %d/%d sign %+.0f, residual error max %.1f deg", c.cal.Ax, c.cal.Ay, c.cal.Sign, maxres)
}
