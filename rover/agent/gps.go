package main

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GPS - Quectel LC29H (dual-band, RTK capable) on /dev/ttyS2 @115200, NMEA 0183.
// (the stock firmware uses the same port and configures it with $PQTMCFGMSGRATE...)
type GPSFix struct {
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Alt     float64 `json:"alt"`
	Fix     int     `json:"fix"` // 0 none, 1 GPS, 2 DGPS, 4 RTK fix, 5 RTK float
	Sats    int     `json:"sats"`
	HDOP    float64 `json:"hdop"`
	SpeedK  float64 `json:"kmh"`
	Course  float64 `json:"course"`
	Age     float64 `json:"age"` // seconds since the last valid position
	t       time.Time
	courseT time.Time // time of the last valid course from RMC
}

type GPS struct {
	mu  sync.Mutex
	fix GPSFix
}

func nmeaCmd(body string) string {
	var c byte
	for i := 0; i < len(body); i++ {
		c ^= body[i]
	}
	return fmt.Sprintf("$%s*%02X\r\n", body, c)
}

func (g *GPS) Configure(w io.Writer) {
	for _, s := range []string{
		"PQTMCFGMSGRATE,W,GGA,1", "PQTMCFGMSGRATE,W,RMC,1",
		"PQTMCFGMSGRATE,W,GSV,0", "PQTMCFGMSGRATE,W,GSA,0",
		"PQTMCFGMSGRATE,W,GLL,0", "PQTMCFGMSGRATE,W,VTG,0",
	} {
		w.Write([]byte(nmeaCmd(s)))
		time.Sleep(50 * time.Millisecond)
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

func (g *GPS) Parse(line string) {
	if len(line) < 7 || line[0] != '$' {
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
	typ := f[0][3:]
	g.mu.Lock()
	defer g.mu.Unlock()
	switch typ {
	case "GGA":
		if len(f) < 10 {
			return
		}
		q, _ := strconv.Atoi(f[6])
		g.fix.Fix = q
		g.fix.Sats, _ = strconv.Atoi(f[7])
		g.fix.HDOP, _ = strconv.ParseFloat(f[8], 64)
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
	}
}

func (g *GPS) Get() GPSFix {
	g.mu.Lock()
	defer g.mu.Unlock()
	f := g.fix
	if f.t.IsZero() {
		f.Age = -1
	} else {
		f.Age = float64(time.Since(f.t).Milliseconds()) / 1000
	}
	return f
}
