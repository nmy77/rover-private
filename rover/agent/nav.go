package main

// Waypoint navigation - runs on the rover itself (survives short LTE drop-outs).
//
// Heading: MCU compass (fast) + compass offset learned from the GPS course while driving straight.
//          Until the offset is known, the rover briefly drives straight to learn it.
// Safety: without a GPS fix it stops and waits; manual input (drive/estop) pauses the mission;
//         a longer loss of the server link pauses the mission.

import (
	"log"
	"math"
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
	Off    float64 `json:"off"`
	OffOK  bool    `json:"off_ok"`
	Speed  float64 `json:"speed"`
	Radius float64 `json:"radius"`
	Msg    string  `json:"msg"`
}

type Nav struct {
	MCU *MCU
	GPS *GPS

	LinkTimeout time.Duration // pause the mission after this long without a server link (0 = never)
	CompassSign float64       // 1 = compass increases clockwise, -1 = counter-clockwise
	TurnMax     float64       // max. turn rate (0..1)

	mu       sync.Mutex
	wps      [][2]float64
	idx      int
	state    string
	msg      string
	speed    float64
	radius   float64
	off      float64
	offN     int
	lastAng  float64
	linkUp   bool
	linkDown time.Time
	st       NavStatus
}

func NewNav(m *MCU, g *GPS) *Nav {
	return &Nav{MCU: m, GPS: g, state: "idle", speed: 0.4, radius: 2.5, LinkTimeout: 15 * time.Second,
		CompassSign: 1, TurnMax: 0.6, linkUp: true}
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

// distBrg - distance (m) and bearing (deg) from point 1 to point 2 (flat-earth approximation, fine for tens of km).
func distBrg(lat1, lon1, lat2, lon2 float64) (float64, float64) {
	const R = 6371000.0
	rad := math.Pi / 180
	dy := (lat2 - lat1) * rad * R
	dx := (lon2 - lon1) * rad * R * math.Cos((lat1+lat2)/2*rad)
	return math.Hypot(dx, dy), wrap360(math.Atan2(dx, dy) / rad)
}

func (n *Nav) Start(wps [][2]float64, speed, radius float64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(wps) == 0 {
		return
	}
	n.wps = wps
	n.idx = 0
	if speed > 0 {
		n.speed = clamp(speed, 0.1, 1)
	}
	if radius > 0 {
		n.radius = clamp(radius, 0.5, 20)
	}
	n.state = "running"
	n.msg = "started"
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
		n.msg = "resumed"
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
	return s
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// heading - current heading (deg, 0 = north, clockwise).
func (n *Nav) heading(fix GPSFix) (float64, string, bool) {
	comp, compOK := n.MCU.Heading()
	gpsFresh := fix.SpeedK > 1.5 && !fix.courseT.IsZero() && time.Since(fix.courseT) < 2*time.Second
	if compOK {
		c := wrap360(float64(comp) * n.CompassSign)
		// learn the compass offset from the GPS course - only while driving straight
		if gpsFresh && math.Abs(n.lastAng) < 0.15 {
			d := wrap180(fix.Course - c)
			if n.offN == 0 {
				n.off = d
			} else {
				n.off = wrap180(n.off + 0.25*wrap180(d-n.off))
			}
			n.offN++
		}
		if n.offN >= 3 {
			return wrap360(c + n.off), "kompas+GPS", true
		}
	}
	if gpsFresh {
		return fix.Course, "GPS", true
	}
	return 0, "", false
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
	if n.state != "running" {
		n.lastAng = 0
		return
	}
	if !n.linkUp && n.LinkTimeout > 0 && time.Since(n.linkDown) > n.LinkTimeout {
		n.state, n.msg = "paused", "server link lost"
		n.MCU.Stop()
		log.Printf("nav: paused - server link lost")
		return
	}
	fix := n.GPS.Get()
	if fix.Fix <= 0 || fix.Age < 0 || fix.Age > 3 {
		n.msg = "waiting for GPS"
		n.MCU.Stop()
		return
	}
	wp := n.wps[n.idx]
	d, b := distBrg(fix.Lat, fix.Lon, wp[0], wp[1])
	radius := n.radius
	if fix.Fix == 4 && radius > 1 { // RTK fix -> tighter radius
		radius = 1
	}
	n.st.Dist, n.st.Brg = math.Round(d*10)/10, math.Round(b)
	if d < radius {
		n.idx++
		if n.idx >= len(n.wps) {
			n.state, n.msg = "done", "destination reached"
			n.MCU.Stop()
			log.Printf("nav: destination reached")
			return
		}
		n.msg = "waypoint reached"
		log.Printf("nav: waypoint %d/%d reached", n.idx, len(n.wps))
		return
	}
	h, src, ok := n.heading(fix)
	n.st.HSrc = src
	if !ok {
		// heading unknown yet -> drive straight briefly so GPS can measure the course
		n.msg = "finding heading (driving straight)"
		n.lastAng = 0
		n.MCU.Drive(n.speed*0.7, 0)
		return
	}
	e := wrap180(b - h)
	n.st.Head, n.st.Herr = math.Round(h), math.Round(e)
	ang := -clamp(e/45, -1, 1) * n.TurnMax // positive ang = left; e > 0 = target is to the right
	lin := n.speed
	if math.Abs(e) > 70 {
		lin = 0 // turn on the spot
	} else {
		lin *= math.Max(0.2, math.Cos(e*math.Pi/180))
	}
	if d < 4 {
		lin *= math.Max(0.4, d/4) // slow down near the waypoint
	}
	n.msg = "driving"
	n.lastAng = ang
	n.MCU.Drive(lin, ang)
}
