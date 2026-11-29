package main

// Magnetometer calibration and heading computation - done on the agent side, the same way the
// original firmware did it (Compass::Calibrate / GetCalibrationParams). The MCU sends raw
// magnetometer values (mag[3]); its own "heading" is distorted by metal and the RTK antenna
// (hard-iron).
//
// Procedure: during calibration the rover is turned and mag[3] values are collected. The centre
// (hard-iron offset) and range (soft-iron scaling) are derived from the per-axis min/max. The two
// axes with the largest range form the horizontal plane. Heading = atan2 of the corrected
// horizontal components. The turn direction and offset are aligned to the MCU heading seen during
// the calibration turn. Absolute north is fine-tuned by nav from the GPS course.

import (
	"encoding/json"
	"log"
	"math"
	"os"
	"sort"
	"sync"
	"time"
)

type compassCal struct {
	Off  [3]float64 `json:"off"`
	Scl  [3]float64 `json:"scl"`
	Ax   int        `json:"ax"`
	Ay   int        `json:"ay"`
	Sign float64    `json:"sign"`
	HOff float64    `json:"hoff"`
}

type Compass struct {
	mu      sync.Mutex
	CalFile string

	calib  bool
	startT time.Time
	min    [3]float64
	max    [3]float64
	sx, sy []float64 // collected horizontal raw values (after axis selection), for direction sign
	rawH   []float64 // our raw heading for each sample
	mcuH   []float64 // MCU heading for each sample (correct sign, distorted offset)
	n      int

	cal  compassCal
	have bool
	cur  [3]float64
}

func (c *Compass) Load() {
	if c.CalFile == "" {
		return
	}
	b, err := os.ReadFile(c.CalFile)
	if err != nil {
		return
	}
	var cc compassCal
	if json.Unmarshal(b, &cc) == nil && (cc.Sign == 1 || cc.Sign == -1) {
		c.mu.Lock()
		c.cal, c.have = cc, true
		c.mu.Unlock()
		log.Printf("compass: calibration loaded (axes %d/%d)", cc.Ax, cc.Ay)
	}
}

func (c *Compass) Start() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calib = true
	c.n = 0
	c.min = [3]float64{1e18, 1e18, 1e18}
	c.max = [3]float64{-1e18, -1e18, -1e18}
	c.mcuH = c.mcuH[:0]
	c.rawH = nil
	c.sx = c.sx[:0]
	c.sy = c.sy[:0]
	c.startT = time.Now()
	log.Printf("compass: calibration START - slowly turn the rover at least 1-2 full turns")
}

// Add - every MCU report: the current magnetometer value and the MCU heading.
func (c *Compass) Add(mag [3]int, mcuHead int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 0; i < 3; i++ {
		c.cur[i] = float64(mag[i])
	}
	if !c.calib {
		return
	}
	for i := 0; i < 3; i++ {
		v := float64(mag[i])
		if v < c.min[i] {
			c.min[i] = v
		}
		if v > c.max[i] {
			c.max[i] = v
		}
	}
	// We keep the raw samples of all 3 axes indirectly via min/max; for the turn direction we
	// need a time sequence - store the components and the MCU heading (axes are chosen at the end).
	c.sx = append(c.sx, float64(mag[0]), float64(mag[1]), float64(mag[2]))
	c.mcuH = append(c.mcuH, float64(mcuHead))
	c.n++
	if c.n > 4000 { // ~ a few minutes; enough
		c.calib = false
	}
}

// State - SampleCount, Calibrating - for telemetry.
func (c *Compass) State() (bool, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calib, c.n, c.have
}

func unwrapNet(seq []float64) float64 {
	if len(seq) < 2 {
		return 0
	}
	net, prev := 0.0, seq[0]
	for _, v := range seq[1:] {
		net += wrap180(v - prev)
		prev = v
	}
	return net
}

// End - compute the calibration. Returns true on success.
func (c *Compass) End() (bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calib = false
	rng := [3]float64{}
	for i := 0; i < 3; i++ {
		rng[i] = c.max[i] - c.min[i]
	}
	order := []int{0, 1, 2}
	sort.Slice(order, func(a, b int) bool { return rng[order[a]] > rng[order[b]] })
	ax, ay := order[0], order[1]
	if c.n < 40 {
		log.Printf("compass: END fail samples=%d", c.n)
		return false, "too few samples"
	}
	if rng[ax] < 60 || rng[ay] < 60 {
		log.Printf("compass: END fail rng=%.0f/%.0f n=%d", rng[ax], rng[ay], c.n)
		return false, "magnetometer range too small"
	}
	var off, scl [3]float64
	for i := 0; i < 3; i++ {
		off[i] = (c.max[i] + c.min[i]) / 2
		scl[i] = 1
	}
	ra, rb := rng[ax]/2, rng[ay]/2
	avg := (ra + rb) / 2
	if ra > 1 {
		scl[ax] = avg / ra
	}
	if rb > 1 {
		scl[ay] = avg / rb
	}
	// our raw heading for each sample from the selected axes
	raw := make([]float64, c.n)
	for k := 0; k < c.n; k++ {
		mx := (c.sx[3*k+ax] - off[ax]) * scl[ax]
		my := (c.sx[3*k+ay] - off[ay]) * scl[ay]
		raw[k] = wrap360(math.Atan2(my, mx) * 180 / math.Pi)
	}
	// turn direction from the MCU heading (that one has the correct sign)
	sign := 1.0
	if unwrapNet(raw)*unwrapNet(c.mcuH) < 0 {
		sign = -1
	}
	// offset: circular mean (mcuHead - sign*raw)
	var ss, cc float64
	for k := 0; k < c.n; k++ {
		d := (c.mcuH[k] - sign*raw[k]) * math.Pi / 180
		ss += math.Sin(d)
		cc += math.Cos(d)
	}
	hoff := math.Atan2(ss, cc) * 180 / math.Pi
	c.cal = compassCal{Off: off, Scl: scl, Ax: ax, Ay: ay, Sign: sign, HOff: hoff}
	c.have = true
	// free memory
	c.sx, c.mcuH, c.rawH = nil, nil, nil
	c.save()
	log.Printf("compass: calibration DONE (axes %d/%d, samples %d, range %.0f/%.0f, sign %+.0f)",
		ax, ay, c.n, rng[ax], rng[ay], sign)
	return true, ""
}

func (c *Compass) save() {
	if c.CalFile == "" {
		return
	}
	b, _ := json.Marshal(c.cal)
	go os.WriteFile(c.CalFile, b, 0644)
}

// Heading - calibrated heading (deg, 0=north in the MCU convention). North is fine-tuned by nav from GPS.
func (c *Compass) Heading() (float64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.have {
		return 0, false
	}
	mx := (c.cur[c.cal.Ax] - c.cal.Off[c.cal.Ax]) * c.cal.Scl[c.cal.Ax]
	my := (c.cur[c.cal.Ay] - c.cal.Off[c.cal.Ay]) * c.cal.Scl[c.cal.Ay]
	if mx == 0 && my == 0 {
		return 0, false
	}
	raw := wrap360(math.Atan2(my, mx) * 180 / math.Pi)
	return wrap360(c.cal.Sign*raw + c.cal.HOff), true
}
