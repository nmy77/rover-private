package main

// Waypoint navigation - runs on the rover itself (survives short LTE drop-outs).
//
// Localisation
//   * Position: latest GPS fix, extrapolated to "now" along the current heading (removes the
//     up to 1 s latency of a 1 Hz receiver).
//   * Heading: fused estimate
//       - calibrated MCU compass + north offset learned from the GPS course (works at any speed,
//         even standing still) - the MAIN source,
//       - GPS course derived from RTK position deltas while moving (absolute reference, used until
//         the compass north offset is learned),
//       - gyroscope yaw rate (sign and bias learned automatically), only when enabled.
//     The estimator runs all the time, so manual driving also calibrates it.
// Path following
//   * Pure pursuit along the line from the previous waypoint (or the start position) to the
//     next one: the rover aims at a point "lookahead" metres ahead on that line, so lateral
//     errors are corrected instead of accumulating.
//   * A waypoint counts as reached inside the arrival radius OR when the rover has passed it
//     (crossed the perpendicular through the waypoint) close enough - no circling around a
//     point that GPS noise moved.
//   * Driving in an ARC rather than pivoting in place, plus a breakaway "kick", so the rover
//     actually starts on high-grip surfaces (concrete, pavement) where an in-place pivot stalls.
// Safety: without a GPS fix it stops and waits; manual input (drive/estop) pauses the mission;
//         a longer loss of the server link pauses the mission.

import (
	"encoding/json"
	"log"
	"math"
	"os"
	"sync"
	"time"
)

type NavStatus struct {
	State  string  `json:"state"` // idle | running | paused | done
	Idx    int     `json:"idx"`
	N      int     `json:"n"`
	Dist   float64 `json:"dist"`
	Brg    float64 `json:"brg"`
	Herr   float64 `json:"herr"`
	Head   float64 `json:"head"`
	HSrc   string  `json:"hsrc"`
	XTE    float64 `json:"xte"` // cross-track error from the line (m, + = right)
	Off    float64 `json:"off"`
	OffOK  bool    `json:"off_ok"`
	Gyro   string  `json:"gyro"` // gyroscope state: none | learning | ok
	Speed  float64 `json:"speed"`
	Radius float64 `json:"radius"`
	Msg    string  `json:"msg"`
	// compass (calibration done on the agent side)
	CompCal  string  `json:"comp_cal"`  // off | cal | ok
	CompN    int     `json:"comp_n"`    // number of samples during calibration
	CompHead float64 `json:"comp_head"` // calibrated compass heading (deg) or -1
	TurnSign float64 `json:"turn_sign"` // turn direction (+1/-1)
	TurnOK   bool    `json:"turn_ok"`   // turn direction already verified
}

type Nav struct {
	MCU     *MCU
	GPS     *GPS
	Compass *Compass

	LinkTimeout time.Duration // pause the mission after this long a link loss (0 = never)
	CompassSign float64       // 1 = compass increases clockwise, -1 = counter-clockwise
	TurnMax     float64       // max turn rate (0..1)
	Look        float64       // pure-pursuit lookahead (m); 0 = automatic from the arrival radius
	TurnSign    float64       // turn direction on the HW (1 or -1); learned from the GPS course
	TurnManual  bool          // direction set manually (NAV_TURN_SIGN) -> do not learn
	GyroAxis    int           // index of the yaw axis in the MCU report (default 2 = z)
	GyroHeading bool          // use the gyroscope for heading? (default no - does more harm; GPS course is enough)
	CalFile     string        // where the learned gyroscope / compass offset is saved between restarts

	mu       sync.Mutex
	wps      [][2]float64
	segA     [2]float64 // start of the current segment
	idx      int
	state    string
	msg      string
	speed    float64
	radius   float64
	lastAng  float64
	linkUp   bool
	linkDown time.Time
	st       NavStatus

	// heading estimate
	off      float64 // compass offset (deg)
	offN     int
	h        float64 // fused heading (deg, 0 = north, clockwise)
	hOK      bool
	hT       time.Time // when the heading was last confirmed by an absolute source
	hSrc     string
	lastCrsT time.Time
	// stall detection (breakaway on high-grip surfaces)
	rpmAbs int       // largest |RPM| of the 4 wheels in the last report
	rpmT   time.Time // when it arrived
	stuckT time.Time // since when we send a command but the wheels are stopped
	kickT  time.Time // until when the breakaway "kick" lasts
	// gyroscope
	gyroT     time.Time
	gyroRate  float64 // last yaw rate without offset (in the gyroscope's own sign)
	gyroBias  float64
	gyroBiasN int
	gyroSign  float64 // +1/-1 once learned, 0 = unknown
	gyroEvid  float64
	gyroEvN   int
	gyroSeen  bool
	stillT    time.Time

	hPos      [2]float64 // last position for the motion-derived course (RTK)
	hPosOK    bool
	courseAcq bool      // the heading has already been confirmed by the GPS course in this mission
	acqT      time.Time // start of the "drive straight to acquire heading" phase
	turnEvid  float64   // learning the turn direction (command vs GPS course change correlation)
	turnEvN   int
	turnSet   bool
	prevCrs   float64
	prevCrsT  time.Time

	// gyroscope axis diagnostics (NAV_GYRO_DEBUG=1)
	dbg     bool
	dbgSum  [3]float64
	dbgT    time.Time
	dbgLogT time.Time

	navdbg  bool
	navLogT time.Time
}

func NewNav(m *MCU, g *GPS) *Nav {
	n := &Nav{MCU: m, GPS: g, state: "idle", speed: 0.4, radius: 2.5, LinkTimeout: 15 * time.Second,
		CompassSign: 1, TurnMax: 0.5, TurnSign: 1, GyroAxis: 2, linkUp: true}
	return n
}

type navCal struct {
	GyroSign float64 `json:"gyro_sign"`
	GyroAxis int     `json:"gyro_axis"`
	Off      float64 `json:"compass_offset"`
	OffOK    bool    `json:"compass_offset_ok"`
	TurnSign float64 `json:"turn_sign"`
}

// LoadCal - restore the calibration learned in previous runs.
func (n *Nav) LoadCal() {
	b, err := os.ReadFile(n.CalFile)
	if n.CalFile == "" || err != nil {
		return
	}
	var c navCal
	if json.Unmarshal(b, &c) != nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if c.GyroAxis == n.GyroAxis && (c.GyroSign == 1 || c.GyroSign == -1) {
		n.gyroSign = c.GyroSign
	}
	if c.OffOK {
		n.off, n.offN = c.Off, 3
	}
	if !n.TurnManual && (c.TurnSign == 1 || c.TurnSign == -1) {
		n.TurnSign, n.turnSet = c.TurnSign, true
	}
	log.Printf("nav: calibration loaded (gyro %+.0f, compass offset %.0f, turn sign %+.0f)", n.gyroSign, n.off, n.TurnSign)
}

// ResetOff - clear the learned compass north offset. Called after a compass (re)calibration,
// because a new calibration changes the compass reference and the old offset would give the wrong
// heading. After the reset, the next drive runs the "aligning" bootstrap and the offset is
// re-learned from the GPS course.
func (n *Nav) ResetOff() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.off, n.offN = 0, 0
	n.hOK = false
	n.saveCal()
	log.Printf("nav: north offset cleared (after compass calibration) - will be re-learned from GPS")
}

// saveCal - call with n.mu held.
func (n *Nav) saveCal() {
	if n.CalFile == "" {
		return
	}
	b, _ := json.Marshal(navCal{GyroSign: n.gyroSign, GyroAxis: n.GyroAxis, Off: round1(n.off), OffOK: n.offN >= 3, TurnSign: n.TurnSign})
	go os.WriteFile(n.CalFile, b, 0644)
}

func wrap180(a float64) float64 {
	a = math.Mod(a+180, 360)
	if a < 0 {
		a += 360
	}
	return a - 180
}

func wrap360(a float64) float64 {
	a = math.Mod(a, 360)
	if a < 0 {
		a += 360
	}
	return a
}

// distBrg - distance (m) and bearing (deg) from point 1 to point 2 (planar approximation, good to tens of km).
func distBrg(lat1, lon1, lat2, lon2 float64) (float64, float64) {
	dx, dy := enu(lat1, lon1, lat2, lon2)
	return math.Hypot(dx, dy), wrap360(math.Atan2(dx, dy) * 180 / math.Pi)
}

// enu - offset of point 2 relative to point 1 in east/north (m).
func enu(lat1, lon1, lat2, lon2 float64) (float64, float64) {
	const R = 6371000.0
	rad := math.Pi / 180
	dy := (lat2 - lat1) * rad * R
	dx := (lon2 - lon1) * rad * R * math.Cos((lat1+lat2)/2*rad)
	return dx, dy
}

// offsetLL - shift a point by metres east/north.
func offsetLL(lat, lon, dx, dy float64) (float64, float64) {
	const R = 6371000.0
	rad := math.Pi / 180
	return lat + dy/R/rad, lon + dx/(R*math.Cos(lat*rad))/rad
}

func (n *Nav) Start(wps [][2]float64, speed, radius float64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(wps) == 0 {
		return
	}
	n.wps = wps
	n.idx = 0
	n.segA = wps[0]
	if f := n.GPS.Get(); f.Fix > 0 && f.Age >= 0 && f.Age < 3 {
		n.segA = [2]float64{f.Lat, f.Lon}
	}
	if speed > 0 {
		n.speed = clamp(speed, 0.1, 1)
	}
	if radius > 0 {
		n.radius = clamp(radius, 0.2, 20)
	}
	n.state = "running"
	n.courseAcq = false
	n.acqT = time.Time{}
	n.msg = "start"
	log.Printf("nav: start %d waypoints, speed %.2f, radius %.1f m", len(wps), n.speed, n.radius)
}

func (n *Nav) Pause(why string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.state == "running" {
		n.state = "paused"
		n.msg = why
		log.Printf("nav: paused (%s)", why)
	}
}

func (n *Nav) Resume() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.state == "paused" && n.idx < len(n.wps) {
		n.state = "running"
		n.courseAcq = false
		n.acqT = time.Time{}
		n.msg = "resuming"
		// continue from the current position (the rover may have been moved manually meanwhile)
		if f := n.GPS.Get(); f.Fix > 0 && f.Age >= 0 && f.Age < 3 {
			n.segA = [2]float64{f.Lat, f.Lon}
		}
	}
}

func (n *Nav) Abort() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.state != "idle" {
		log.Printf("nav: aborted")
	}
	n.state = "idle"
	n.wps = nil
	n.idx = 0
	n.msg = ""
}

func (n *Nav) Running() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.state == "running"
}

func (n *Nav) SetLink(up bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if up {
		n.linkUp = true
	} else if n.linkUp {
		n.linkUp = false
		n.linkDown = time.Now()
	}
}

func (n *Nav) Status() NavStatus {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.st
	s.State, s.Idx, s.N, s.Msg = n.state, n.idx, len(n.wps), n.msg
	s.Speed, s.Radius, s.Off, s.OffOK = n.speed, n.radius, round1(n.off), n.offN >= 3
	s.Gyro = n.gyroState()
	s.TurnSign = n.TurnSign
	s.TurnOK = n.turnSet || n.TurnManual
	s.CompHead = -1
	if n.Compass != nil {
		cal, cn, have := n.Compass.State()
		switch {
		case cal:
			s.CompCal = "cal"
		case have:
			s.CompCal = "ok"
		default:
			s.CompCal = "off"
		}
		s.CompN = cn
		if h, ok := n.Compass.Heading(); ok {
			hh := h
			if n.offN >= 3 { // aligned to north by the learned GPS offset
				hh = wrap360(h*n.CompassSign + n.off)
			}
			s.CompHead = math.Round(hh)
		}
	}
	if n.hOK {
		s.Head, s.HSrc = math.Round(n.h), n.hSrc
	}
	return s
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// kickMag raises |v| to at least floor and keeps the sign (0 stays 0).
func kickMag(v, floor float64) float64 {
	switch {
	case v == 0:
		return 0
	case v < 0:
		if -v < floor {
			return -floor
		}
	default:
		if v < floor {
			return floor
		}
	}
	return v
}

func (n *Nav) gyroState() string {
	switch {
	case !n.gyroSeen:
		return "none"
	case n.gyroSign == 0:
		return "learning"
	}
	return "ok"
}

// OnReport - called for every MCU report (gyroscope integration, RPM, compass sample).
func (n *Nav) OnReport(r *Report) {
	if n.GyroAxis < 0 || n.GyroAxis > 2 {
		return
	}
	if n.Compass != nil {
		n.Compass.Add(r.Mag, r.Heading)
	}
	gz := r.Gyro[n.GyroAxis]
	now := time.Now()
	spd, ang := n.MCU.Cmd()
	n.mu.Lock()
	defer n.mu.Unlock()
	// largest |RPM| of the 4 wheels - for stall detection in step()
	ra := 0
	for _, v := range r.RPM {
		if v < 0 {
			v = -v
		}
		if v > ra {
			ra = v
		}
	}
	n.rpmAbs, n.rpmT = ra, now
	if n.dbg {
		dt := 0.0
		if !n.dbgT.IsZero() {
			dt = now.Sub(n.dbgT).Seconds()
		}
		n.dbgT = now
		if dt > 0 && dt < 0.5 {
			for i := 0; i < 3; i++ {
				n.dbgSum[i] += r.Gyro[i] * dt
			}
		}
		if now.Sub(n.dbgLogT) > time.Second {
			n.dbgLogT = now
			log.Printf("gyrodbg: rate[x=%.1f y=%.1f z=%.1f] integ[x=%.0f y=%.0f z=%.0f] cmd(sp=%d ang=%d)",
				r.Gyro[0], r.Gyro[1], r.Gyro[2], n.dbgSum[0], n.dbgSum[1], n.dbgSum[2], spd, ang)
		}
	}
	if gz != 0 {
		n.gyroSeen = true
	}
	dt := 0.0
	if !n.gyroT.IsZero() {
		dt = now.Sub(n.gyroT).Seconds()
	}
	n.gyroT = now
	// bias: average while the rover should be standing still (after 1 s of rest)
	if spd == 0 && ang == 0 {
		if n.stillT.IsZero() {
			n.stillT = now
		}
		if now.Sub(n.stillT) > time.Second && math.Abs(gz) < 5 {
			k := 0.05
			if n.gyroBiasN < 20 {
				k = 1 / float64(n.gyroBiasN+1)
			}
			n.gyroBias += k * (gz - n.gyroBias)
			n.gyroBiasN++
		}
	} else {
		n.stillT = time.Time{}
	}
	rate := gz - n.gyroBias
	n.gyroRate = rate
	// sign: correlation of yaw rate with the turn command (angular > 0 = right = heading increases)
	if n.gyroSign == 0 && math.Abs(float64(ang)) >= 25 && math.Abs(rate) > 8 {
		n.gyroEvid += float64(ang) * rate
		n.gyroEvN++
		if n.gyroEvN >= 15 {
			if n.gyroEvid > 0 {
				n.gyroSign = 1
			} else {
				n.gyroSign = -1
			}
			log.Printf("nav: gyroscope sign learned: %+.0f (axis %d)", n.gyroSign, n.GyroAxis)
			n.saveCal()
		}
	}
	if n.GyroHeading && n.gyroSign != 0 && n.hOK && dt > 0 && dt < 1.2 {
		n.h = wrap360(n.h + n.gyroSign*rate*dt)
	}
}

func (n *Nav) gyroOK() bool {
	return n.GyroHeading && n.gyroSign != 0 && !n.gyroT.IsZero() && time.Since(n.gyroT) < 1500*time.Millisecond
}

// updateHeading - fuses the compass, gyroscope and GPS course. Called every 100 ms.
func (n *Nav) updateHeading(fix GPSFix) {
	var compF float64
	compOK := false
	if n.Compass != nil {
		if h, ok := n.Compass.Heading(); ok {
			compF, compOK = h, true
		}
	}

	// Course from POSITION MOTION (not from RMC). At low speed the receiver stops reporting the
	// course, but RTK has centimetre accuracy, so the heading can be computed reliably even from a
	// small position shift.
	haveCourse := false
	var course float64
	if fix.Fix > 0 && fix.Age >= 0 && fix.Age < 2 {
		thr := 1.5 // how far it must move for the course to be reliable (depends on accuracy)
		if fix.Fix == 4 {
			thr = 0.3
		} else if fix.Fix == 5 {
			thr = 0.7
		}
		if !n.hPosOK {
			n.hPos, n.hPosOK = [2]float64{fix.Lat, fix.Lon}, true
		} else if dd, cc := distBrg(n.hPos[0], n.hPos[1], fix.Lat, fix.Lon); dd > thr {
			course, haveCourse = cc, true
			n.hPos = [2]float64{fix.Lat, fix.Lon}
		}
	}
	turning := math.Abs(n.lastAng) > 0.25

	var c float64
	if compOK {
		c = wrap360(compF * n.CompassSign)
		// aligning the compass to north - learned from the motion course, only while driving straight
		if haveCourse && !turning {
			d := wrap180(course - c)
			if n.offN == 0 {
				n.off = d
			} else {
				n.off = wrap180(n.off + 0.25*wrap180(d-n.off))
			}
			n.offN++
			if n.offN == 3 || n.offN%30 == 0 {
				n.saveCal()
			}
		}
	}

	switch {
	case compOK && n.offN >= 3:
		// MAIN SOURCE: calibrated compass + north offset. Works at any speed and standing still.
		n.h, n.hOK, n.hSrc = wrap360(c+n.off), true, "compass"
		n.hT = time.Now()
	case haveCourse:
		// compass not aligned yet -> course from motion
		n.h, n.hOK, n.hSrc = course, true, "motion"
		n.hT = time.Now()
		n.courseAcq = true
	case compOK && !n.hOK:
		n.h, n.hOK, n.hSrc = c, true, "compass?"
		n.hT = time.Now()
	default:
		if n.hOK {
			n.hT = time.Now()
		}
	}
}

// position - GPS position extrapolated to "now" along the direction of travel.
func (n *Nav) position(fix GPSFix) (float64, float64) {
	age := math.Min(fix.Age, 1.5)
	if age <= 0 || !n.hOK || fix.SpeedK < 0.5 {
		return fix.Lat, fix.Lon
	}
	v := fix.SpeedK / 3.6
	d := v * age
	r := n.h * math.Pi / 180
	return offsetLL(fix.Lat, fix.Lon, d*math.Sin(r), d*math.Cos(r))
}

func (n *Nav) Run() {
	t := time.NewTicker(100 * time.Millisecond)
	for range t.C {
		n.step()
	}
}

func (n *Nav) step() {
	n.mu.Lock()
	defer n.mu.Unlock()
	fix := n.GPS.Get()
	n.updateHeading(fix)
	if n.state != "running" {
		n.lastAng = 0
		return
	}
	if !n.linkUp && n.LinkTimeout > 0 && time.Since(n.linkDown) > n.LinkTimeout {
		n.state, n.msg = "paused", "link lost"
		n.MCU.Stop()
		log.Printf("nav: paused - link lost")
		return
	}
	if fix.Fix <= 0 || fix.Age < 0 || fix.Age > 3 {
		n.msg = "waiting for GPS"
		n.MCU.Stop()
		return
	}
	// If the heading is not known yet (no source) or the compass is not aligned to north, drive
	// straight for a bit - the rover picks up speed, GPS gives a course and that aligns the compass.
	// After that the heading is known at all times.
	compCal := false
	if n.Compass != nil {
		_, _, compCal = n.Compass.State()
	}
	if !n.hOK || (compCal && n.offN < 3) {
		n.msg = "aligning compass (driving straight)"
		n.lastAng = 0
		lin := n.speed
		if lin < 0.5 {
			lin = 0.5
		}
		if n.navdbg && time.Since(n.navLogT) > time.Second {
			n.navLogT = time.Now()
			log.Printf("navstep: ALIGNING head=%.0f(%s) course=%.0f off=%.0f offN=%d fix=%d kmh=%.1f",
				n.h, n.hSrc, fix.Course, round1(n.off), n.offN, fix.Fix, fix.SpeedK)
		}
		n.MCU.Drive(lin, 0)
		return
	}
	lat, lon := n.position(fix)
	wp := n.wps[n.idx]
	d, _ := distBrg(lat, lon, wp[0], wp[1])

	// segment geometry in metres, origin = point B
	ax, ay := enu(wp[0], wp[1], n.segA[0], n.segA[1])
	px, py := enu(wp[0], wp[1], lat, lon)
	sx, sy := -ax, -ay // A -> B
	L := math.Hypot(sx, sy)
	along, xte := 0.0, 0.0
	if L > 0.3 {
		ux, uy := sx/L, sy/L
		// position relative to A
		qx, qy := px-ax, py-ay
		along = qx*ux + qy*uy
		xte = qx*uy - qy*ux // + = right of the line A->B
	}
	n.st.Dist, n.st.XTE = math.Round(d*10)/10, math.Round(xte*10)/10

	radius := n.radius
	final := n.idx == len(n.wps)-1
	if final {
		radius *= 0.5 // stop as close as possible to the last point ("passed" catches the crossing)
	}
	passed := L > 0.3 && along >= L && math.Abs(xte) < math.Max(1.5, 2*n.radius)
	if d < radius || passed {
		n.idx++
		how := "reached"
		if d >= radius {
			how = "passed"
		}
		if n.idx >= len(n.wps) {
			n.state, n.msg = "done", "goal "+how
			n.MCU.Stop()
			log.Printf("nav: goal %s (%.1f m)", how, d)
			return
		}
		n.segA = wp
		n.msg = "waypoint " + how
		log.Printf("nav: waypoint %d/%d %s (%.1f m)", n.idx, len(n.wps), how, d)
		return
	}

	// pure-pursuit target on the segment. The lookahead is DECOUPLED from the arrival radius: the
	// radius only decides when a waypoint is reached, not how tightly the line is tracked. Too short a
	// lookahead (small radius + accurate RTK) caused weaving/hunting. A 1.2 m floor keeps a smooth arc.
	look := n.Look
	if look <= 0 {
		look = math.Max(1.2, 1.5*radius) // grows for large radii, but never below 1.2 m
	}
	look = clamp(look, 0.8, 4)
	tx, ty := 0.0, 0.0 // target relative to B
	if L > 0.3 && along+look < L {
		s := math.Max(along, 0) + look
		tx, ty = ax+sx/L*s, ay+sy/L*s
	}
	b := wrap360(math.Atan2(tx-px, ty-py) * 180 / math.Pi)
	n.st.Brg = math.Round(b)

	e := wrap180(b - n.h)
	n.st.Herr = math.Round(e)

	// The heading is reliable (compass) at any speed, so we can turn towards the goal first and
	// then go. At a large error the rover turns in place, otherwise it drives forward and corrects.
	ang := -clamp(e/35, -1, 1) * n.TurnMax * n.TurnSign
	ae := math.Abs(e)
	// Drive in an ARC rather than a pivot: keep a forward component even while turning, so the
	// wheels ROLL (rolling friction << breakaway when scrubbing in place). An in-place pivot
	// (lin=0) often will not start on a high-grip surface (concrete, pavement).
	var lin float64
	switch {
	case ae > 110:
		// the goal is almost behind: a slow creep + stronger turn, but still rolling
		lin = 0.22 * n.speed
		ang = -clamp(e/35, -1, 1) * math.Max(n.TurnMax, 0.7) * n.TurnSign
	default:
		lin = n.speed * math.Max(0.4, math.Cos(e*math.Pi/180))
		if lin < 0.3 {
			lin = 0.3 // minimum forward component so the rover starts by rolling
		}
	}
	if final && d < 3 {
		lin *= math.Max(0.35, d/3) // slow down before the last point
	}

	// BREAKAWAY "kick": if we send a command but the wheels have been stopped for a while (static
	// friction), briefly boost the command so the rover breaks free; it returns to normal once moving.
	nowT := time.Now()
	moving := n.rpmAbs > 3 && nowT.Sub(n.rpmT) < time.Second
	if (lin != 0 || ang != 0) && !moving {
		if n.stuckT.IsZero() {
			n.stuckT = nowT
		} else if nowT.Sub(n.stuckT) > 500*time.Millisecond && nowT.After(n.kickT) {
			n.kickT = nowT.Add(500 * time.Millisecond)
		}
	} else {
		n.stuckT = time.Time{}
	}
	kicking := nowT.Before(n.kickT)
	if kicking {
		lin = kickMag(lin, 0.4) // keep the sign, raise the magnitude
		ang = kickMag(ang, 0.9)
		n.msg = "breakaway"
	} else {
		n.msg = "driving"
	}
	n.lastAng = ang
	if n.navdbg && time.Since(n.navLogT) > time.Second {
		n.navLogT = time.Now()
		log.Printf("navstep: wp=%d/%d dist=%.1f brg=%.0f head=%.0f(%s) course=%.0f err=%.0f off=%.0f xte=%.1f lin=%.2f ang=%.2f fix=%d kmh=%.1f",
			n.idx+1, len(n.wps), d, b, n.h, n.hSrc, fix.Course, e, round1(n.off), xte, lin, ang, fix.Fix, fix.SpeedK)
	}
	if kicking {
		n.MCU.DriveKick(lin, ang) // breakaway: bypasses the max-speed cap
	} else {
		n.MCU.Drive(lin, ang)
	}
}
