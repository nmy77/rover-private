package main

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GPS - Quectel LC29H on /dev/ttyS2 @115200, NMEA 0183.
// (the original firmware uses the same port and configures it via $PQTMCFGMSGRATE...)
//
// LC29H comes in several variants: AA = standard (SBAS), BA/DA/EA = with RTK support.
// The variant is read from the module ($PQTMVERNO / $PAIR021) and sent in telemetry.
// RTK variants accept RTCM3 corrections written into the same UART (see WriteRTCM).
type GPSFix struct {
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Alt     float64 `json:"alt"`
	Fix     int     `json:"fix"` // 0 none, 1 GPS, 2 DGPS/SBAS, 4 RTK fix, 5 RTK float
	Sats    int     `json:"sats"`
	HDOP    float64 `json:"hdop"`
	SpeedK  float64 `json:"kmh"`
	Course  float64 `json:"course"`
	Age     float64 `json:"age"`               // seconds since the last valid position
	Acc     float64 `json:"acc"`               // estimated horizontal accuracy (m, 1 sigma)
	AccSrc  string  `json:"acc_src,omitempty"` // "gst" = reported by the receiver, "est" = estimated from HDOP/fix type
	DiffAge float64 `json:"dage,omitempty"`    // age of the differential corrections (s) from GGA
	Ver     string  `json:"ver,omitempty"`     // module firmware version
	Variant string  `json:"variant,omitempty"` // AA, BA, DA, EA, ...
	RTKCap  bool    `json:"rtk_capable"`
	RTCM    uint64  `json:"rtcm"`               // RTCM bytes written to the receiver
	RTCMAge float64 `json:"rtcm_age,omitempty"` // seconds since the last RTCM data (-1 = never)
	t       time.Time
	courseT time.Time // time of the last valid course from RMC
}

type GPS struct {
	mu      sync.Mutex
	fix     GPSFix
	w       io.Writer
	wmu     sync.Mutex
	gstAcc  float64
	gstT    time.Time
	rtcmT   time.Time
	verTry  int
	OnRTCM  func([]byte) // for the simulator
	FixRate int          // ms between positions (0 = keep the module's setting)
}

var reVariant = regexp.MustCompile(`LC29H([A-Z]{2})`)

func nmeaCmd(body string) string {
	var c byte
	for i := 0; i < len(body); i++ {
		c ^= body[i]
	}
	return fmt.Sprintf("$%s*%02X\r\n", body, c)
}

func (g *GPS) send(body string) {
	g.wmu.Lock()
	defer g.wmu.Unlock()
	if g.w != nil {
		g.w.Write([]byte(nmeaCmd(body)))
	}
}

func (g *GPS) Configure(w io.Writer) {
	g.w = w
	cmds := []string{
		"PQTMCFGMSGRATE,W,GGA,1", "PQTMCFGMSGRATE,W,RMC,1",
		"PQTMCFGMSGRATE,W,GST,1", // accuracy estimate (modules without support ignore it)
		"PQTMCFGMSGRATE,W,GSV,0", "PQTMCFGMSGRATE,W,GSA,0",
		"PQTMCFGMSGRATE,W,GLL,0", "PQTMCFGMSGRATE,W,VTG,0",
	}
	if g.FixRate >= 100 && g.FixRate <= 1000 {
		cmds = append(cmds, fmt.Sprintf("PAIR050,%d", g.FixRate))
	}
	for _, s := range cmds {
		g.send(s)
		time.Sleep(50 * time.Millisecond)
	}
	go g.queryVersion()
}

// queryVersion - asks the module for its firmware version until it answers (max ~1 min).
func (g *GPS) queryVersion() {
	for i := 0; i < 6; i++ {
		g.mu.Lock()
		done := g.fix.Ver != ""
		g.mu.Unlock()
		if done {
			return
		}
		g.send("PQTMVERNO")
		time.Sleep(300 * time.Millisecond)
		g.send("PAIR021")
		time.Sleep(10 * time.Second)
	}
	log.Printf("gps: module did not report a version")
}

// WriteRTCM - forwards RTCM3 corrections to the receiver.
func (g *GPS) WriteRTCM(b []byte) {
	g.wmu.Lock()
	if g.w != nil {
		g.w.Write(b)
	}
	g.wmu.Unlock()
	g.mu.Lock()
	g.fix.RTCM += uint64(len(b))
	g.rtcmT = time.Now()
	g.mu.Unlock()
	if g.OnRTCM != nil {
		g.OnRTCM(b)
	}
}

func (g *GPS) Run(r io.Reader) {
	sc := bufio.NewScanner(r)
	for {
		for sc.Scan() {
			g.Parse(strings.TrimSpace(sc.Text()))
		}
		if err := sc.Err(); err != nil {
			log.Printf("gps: %v", err)
		}
		time.Sleep(time.Second)
		sc = bufio.NewScanner(r)
	}
}

func nmeaCoord(v, hemi string) (float64, bool) {
	if len(v) < 4 {
		return 0, false
	}
	dot := strings.IndexByte(v, '.')
	if dot < 3 {
		return 0, false
	}
	deg, err1 := strconv.ParseFloat(v[:dot-2], 64)
	min, err2 := strconv.ParseFloat(v[dot-2:], 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	d := deg + min/60
	if hemi == "S" || hemi == "W" {
		d = -d
	}
	return d, true
}

func (g *GPS) setVersion(v string) {
	if v == "" || g.fix.Ver != "" {
		return
	}
	g.fix.Ver = v
	if m := reVariant.FindStringSubmatch(v); m != nil {
		g.fix.Variant = m[1]
		switch m[1] {
		case "BA", "DA", "EA":
			g.fix.RTKCap = true
		}
	}
	log.Printf("gps: module %s (variant %s, RTK support: %v)", v, g.fix.Variant, g.fix.RTKCap)
}

func (g *GPS) Parse(line string) {
	if len(line) < 6 || line[0] != '$' {
		return
	}
	if i := strings.IndexByte(line, '*'); i > 0 {
		var c byte
		for k := 1; k < i; k++ {
			c ^= line[k]
		}
		if want, err := strconv.ParseUint(line[i+1:], 16, 8); err != nil || byte(want) != c {
			return
		}
		line = line[:i]
	}
	f := strings.Split(line, ",")
	tag := f[0][1:]
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case tag == "PQTMVERNO" && len(f) > 1:
		g.setVersion(f[1])
		return
	case tag == "PAIR021" && len(f) > 1:
		g.setVersion(f[1])
		return
	case tag == "PAIR001" && len(f) > 2 && f[2] != "0":
		log.Printf("gps: command %s rejected (result %s)", f[1], f[2])
		return
	case strings.HasPrefix(tag, "PQTM") && strings.Contains(line, "ERROR"):
		log.Printf("gps: %s", line)
		return
	}
	if len(tag) < 5 {
		return
	}
	switch tag[2:] {
	case "GGA":
		if len(f) < 10 {
			return
		}
		q, _ := strconv.Atoi(f[6])
		g.fix.Fix = q
		g.fix.Sats, _ = strconv.Atoi(f[7])
		g.fix.HDOP, _ = strconv.ParseFloat(f[8], 64)
		g.fix.DiffAge = 0
		if len(f) > 13 && f[13] != "" {
			g.fix.DiffAge, _ = strconv.ParseFloat(f[13], 64)
		}
		if q > 0 {
			lat, ok1 := nmeaCoord(f[2], f[3])
			lon, ok2 := nmeaCoord(f[4], f[5])
			if ok1 && ok2 {
				g.fix.Lat, g.fix.Lon = lat, lon
				g.fix.Alt, _ = strconv.ParseFloat(f[9], 64)
				g.fix.t = time.Now()
			}
		}
	case "RMC":
		if len(f) < 9 || f[2] != "A" {
			return
		}
		kn, _ := strconv.ParseFloat(f[7], 64)
		g.fix.SpeedK = kn * 1.852
		if c, err := strconv.ParseFloat(f[8], 64); err == nil && f[8] != "" {
			g.fix.Course = c
			g.fix.courseT = time.Now()
		}
	case "GST":
		if len(f) < 8 {
			return
		}
		la, e1 := strconv.ParseFloat(f[6], 64)
		lo, e2 := strconv.ParseFloat(f[7], 64)
		if e1 == nil && e2 == nil && (la > 0 || lo > 0) {
			g.gstAcc = math.Sqrt(la*la + lo*lo)
			g.gstT = time.Now()
		}
	}
}

// estAccuracy - rough estimate of horizontal accuracy (m) from the fix type and HDOP.
func estAccuracy(fix int, hdop float64) float64 {
	if hdop <= 0 {
		hdop = 1
	}
	switch fix {
	case 4:
		return 0.03
	case 5:
		return math.Max(0.2, 0.5*hdop)
	case 2:
		return math.Max(0.6, 1.5*hdop)
	case 1:
		return math.Max(1.2, 2.5*hdop)
	}
	return 0
}

func (g *GPS) Get() GPSFix {
	g.mu.Lock()
	defer g.mu.Unlock()
	f := g.fix
	if f.t.IsZero() {
		f.Age = -1
	} else {
		f.Age = math.Round(float64(time.Since(f.t).Milliseconds())/100) / 10
	}
	if !g.gstT.IsZero() && time.Since(g.gstT) < 3*time.Second {
		f.Acc, f.AccSrc = math.Round(g.gstAcc*100)/100, "gst"
	} else if f.Fix > 0 {
		f.Acc, f.AccSrc = estAccuracy(f.Fix, f.HDOP), "est"
	}
	if g.rtcmT.IsZero() {
		f.RTCMAge = -1
	} else {
		f.RTCMAge = math.Round(time.Since(g.rtcmT).Seconds()*10) / 10
	}
	return f
}
