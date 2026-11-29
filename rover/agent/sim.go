package main

// Hardware simulation for testing on a PC: `roveragent -sim` (MCU, GPS, LTE) and `-simcam` (ffmpeg testsrc).

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type simWorld struct {
	mu             sync.Mutex
	lat, lon, hdg  float64
	speed, ang     int16
	lastCmd        time.Time
	pr             *io.PipeReader
	pw             *io.PipeWriter
	parser         Parser
	rtcmT          time.Time // last received RTK corrections (simulated RTK receiver)
	rtkStart       time.Time
	noiseE, noiseN float64 // slowly varying GPS error (m)
}

func newSimWorld() *simWorld {
	s := &simWorld{lat: 48.14370, lon: 17.10750, hdg: 90}
	s.pr, s.pw = io.Pipe()
	return s
}

type simPort struct{ s *simWorld }

func (p simPort) Read(b []byte) (int, error) { return p.s.pr.Read(b) }
func (p simPort) Write(b []byte) (int, error) {
	s := p.s
	msgs, _ := s.parser.Feed(b)
	for _, m := range msgs {
		switch m[2] {
		case UcpMotorCtl:
			s.mu.Lock()
			s.speed = int16(binary.LittleEndian.Uint16(m[4:]))
			s.ang = int16(binary.LittleEndian.Uint16(m[6:]))
			s.lastCmd = time.Now()
			s.mu.Unlock()
		case UcpKeepAlive:
			go s.pw.Write(frame(UcpKeepAlive, m[3], []byte{0}))
		}
	}
	return len(b), nil
}

func (s *simWorld) mcuPort() io.ReadWriter { return simPort{s} }

var invertSteer = os.Getenv("SIM_INVERT_STEER") == "1"
var realisticCourse = os.Getenv("SIM_REALISTIC_COURSE") == "1"

func (s *simWorld) run(g *GPS) {
	t := time.NewTicker(100 * time.Millisecond)
	n := 0
	g.OnRTCM = func([]byte) {
		s.mu.Lock()
		if s.rtcmT.IsZero() || time.Since(s.rtcmT) > 5*time.Second {
			s.rtkStart = time.Now()
		}
		s.rtcmT = time.Now()
		s.mu.Unlock()
	}
	g.Parse(strings.TrimSpace(nmeaCmd("PQTMVERNO,LC29HDANR11A03S_SIM,2026/01/01,00:00:00")))
	var truth *os.File
	if fn := os.Getenv("SIM_TRUTH_FILE"); fn != "" {
		truth, _ = os.Create(fn)
	}
	for range t.C {
		n++
		s.mu.Lock()
		if time.Since(s.lastCmd) > 500*time.Millisecond { // like the MCU: timeout -> stop
			s.speed, s.ang = 0, 0
		}
		v := float64(s.speed) / 100 * 1.2 // m/s
		w := float64(s.ang) / 100 * 70    // deg/s (positive angular = right)
		if realisticCourse {
			// skid-steer chassis: turning eats the forward motion
			v *= math.Max(0, 1-1.4*math.Abs(float64(s.ang))/100)
		}
		if invertSteer {
			w = -w // test: inverted steering sense (SIM_INVERT_STEER=1)
		}
		s.hdg = math.Mod(s.hdg+w*0.1+360, 360)
		d := v * 0.1
		s.lat += d * math.Cos(s.hdg*math.Pi/180) / 111320
		s.lon += d * math.Sin(s.hdg*math.Pi/180) / (111320 * math.Cos(s.lat*math.Pi/180))
		sp, an, hdg, lat, lon := s.speed, s.ang, s.hdg, s.lat, s.lon
		// receiver model: SBAS ~1 m wandering error, RTK float after 3 s of corrections, fix after 8 s
		q, sigma := 2, 0.8
		if !s.rtcmT.IsZero() && time.Since(s.rtcmT) < 5*time.Second {
			if time.Since(s.rtkStart) > 8*time.Second {
				q, sigma = 4, 0.02
			} else if time.Since(s.rtkStart) > 3*time.Second {
				q, sigma = 5, 0.25
			}
		}
		s.noiseE = clamp(s.noiseE*0.995+rand.NormFloat64()*sigma*0.03, -2*sigma, 2*sigma)
		s.noiseN = clamp(s.noiseN*0.995+rand.NormFloat64()*sigma*0.03, -2*sigma, 2*sigma)
		nE, nN := s.noiseE, s.noiseN
		s.mu.Unlock()
		if truth != nil && n%2 == 0 { // true position for tests (SIM_TRUTH_FILE)
			fmt.Fprintf(truth, "%.8f %.8f %.1f\n", lat, lon, hdg)
		}
		lat, lon = offsetLL(lat, lon, nE, nN)

		p := make([]byte, 36)
		binary.LittleEndian.PutUint16(p[0:], 82)
		rpm := int16(sp) * 2
		for i := 0; i < 4; i++ {
			r := rpm + int16(an)*map[bool]int16{true: 1, false: -1}[i%2 == 0]
			binary.LittleEndian.PutUint16(p[2+2*i:], uint16(r))
		}
		binary.LittleEndian.PutUint16(p[14:], uint16(16384))
		binary.LittleEndian.PutUint16(p[20:], uint16(int16(-w*16.4+rand.NormFloat64()*8))) // gyro z, counter-clockwise positive, with noise
		// magnetometer with simulated hard-iron distortion (the parser reads mag at m[26..] = p[22..])
		mrad := hdg * math.Pi / 180
		mx := 480*math.Cos(mrad) + 300
		my := 360*math.Sin(mrad) - 150
		binary.LittleEndian.PutUint16(p[22:], uint16(int16(mx))) // mag x -> mag[0]
		binary.LittleEndian.PutUint16(p[24:], uint16(int16(my))) // mag y -> mag[1]
		binary.LittleEndian.PutUint16(p[26:], uint16(int16(40))) // mag z -> mag[2] (~ const.)
		// uncalibrated MCU heading = atan2 of the distorted magnetometer (correct sign), m[32]=p[28]
		mh := wrap360(math.Atan2(my, mx) * 180 / math.Pi)
		binary.LittleEndian.PutUint16(p[28:], uint16(int16(mh)))
		p[30] = 3
		p[31] = 116
		binary.LittleEndian.PutUint16(p[32:], 45)
		binary.LittleEndian.PutUint16(p[34:], 41)
		s.pw.Write(frame(UcpReport, byte(n), p))

		if n%10 == 0 {
			now := time.Now().UTC()
			hms := now.Format("150405") + ".00"
			la, lo := math.Abs(lat), math.Abs(lon)
			ns, ew := "N", "E"
			if lat < 0 {
				ns = "S"
			}
			if lon < 0 {
				ew = "W"
			}
			latS := fmt.Sprintf("%02d%07.4f", int(la), (la-float64(int(la)))*60)
			lonS := fmt.Sprintf("%03d%07.4f", int(lo), (lo-float64(int(lo)))*60)
			dage := ""
			if q >= 4 {
				dage = "1.0"
			}
			latS = fmt.Sprintf("%02d%010.7f", int(la), (la-float64(int(la)))*60)
			lonS = fmt.Sprintf("%03d%010.7f", int(lo), (lo-float64(int(lo)))*60)
			g.Parse(strings.TrimSpace(nmeaCmd(fmt.Sprintf("GNGGA,%s,%s,%s,%s,%s,%d,24,0.6,152.0,M,45.0,M,%s,", hms, latS, ns, lonS, ew, q, dage))))
			g.Parse(strings.TrimSpace(nmeaCmd(fmt.Sprintf("GNGST,%s,1.0,1.0,1.0,0,%.3f,%.3f,%.3f", hms, sigma*0.7, sigma*0.7, sigma*1.5))))
			crsField := fmt.Sprintf("%.1f", hdg)
			if realisticCourse && math.Abs(v) < 0.36 { // a real GPS does not report the course at low speed
				crsField = ""
			}
			g.Parse(strings.TrimSpace(nmeaCmd(fmt.Sprintf("GNRMC,%s,A,%s,%s,%s,%s,%.2f,%s,%s,,,A", hms, latS, ns, lonS, ew, math.Abs(v)/0.514444, crsField, now.Format("020106")))))
		}
	}
}

// ---------------- simulated camstream ----------------

var simOut sync.Mutex

func writePkt(cam int, flags byte, pts uint32, data []byte) {
	h := make([]byte, 12)
	h[0], h[1], h[2] = 0xA5, byte(cam), flags
	binary.BigEndian.PutUint32(h[4:], pts)
	binary.BigEndian.PutUint32(h[8:], uint32(len(data)))
	simOut.Lock()
	os.Stdout.Write(h)
	os.Stdout.Write(data)
	simOut.Unlock()
}

func runSimCam() {
	procs := map[int]*exec.Cmd{}
	t0 := time.Now()
	rd := bufio.NewReader(os.Stdin)
	micOn, spkOn := false, false
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			break
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		atoi := func(i int) int {
			if i < len(f) {
				n, _ := strconv.Atoi(f[i])
				return n
			}
			return 0
		}
		cam := atoi(1)
		switch f[0] {
		case "aud": // simulation: audio from the dashboard comes back as the rover "microphone" (loopback)
			buf := make([]byte, cam)
			if _, err := io.ReadFull(rd, buf); err != nil {
				return
			}
			if spkOn && micOn {
				writePkt(CamAudio, FlagOpus, uint32(time.Since(t0).Milliseconds()), buf)
			}
			continue
		case "spk":
			spkOn = cam == 1
			fmt.Fprintln(os.Stderr, "simcam: speaker", spkOn)
			continue
		case "mic":
			micOn = cam == 1
			fmt.Fprintln(os.Stderr, "simcam: mic", micOn)
			continue
		case "spkvol", "micvol":
			continue
		case "start":
			if p := procs[cam]; p != nil {
				p.Process.Kill()
			}
			w, h, fps, kb := atoi(2), atoi(3), atoi(4), atoi(5)
			src := []string{"testsrc2", "smptebars"}[cam%2]
			cmd := exec.Command("ffmpeg", "-loglevel", "error", "-re", "-f", "lavfi", "-i",
				fmt.Sprintf("%s=size=%dx%d:rate=%d", src, w, h, fps),
				"-vf", fmt.Sprintf("drawtext=text='%s %%{localtime}':fontcolor=white:fontsize=%d:x=10:y=10:box=1:boxcolor=black", camNames[cam], h/12),
				"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-profile:v", "baseline",
				"-b:v", fmt.Sprintf("%dk", kb), "-maxrate", fmt.Sprintf("%dk", kb), "-bufsize", fmt.Sprintf("%dk", kb),
				"-g", strconv.Itoa(fps*2), "-x264-params", "aud=1:repeat-headers=1", "-bsf:v", "h264_mp4toannexb", "-f", "h264", "-")
			out, _ := cmd.StdoutPipe()
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				fmt.Fprintln(os.Stderr, "ffmpeg:", err)
				continue
			}
			procs[cam] = cmd
			go splitAnnexB(cam, out, t0)
		case "stop":
			if p := procs[cam]; p != nil {
				p.Process.Kill()
				p.Wait()
				delete(procs, cam)
			}
		case "snap":
			w, h, q := atoi(2), atoi(3), atoi(4)
			go func(cam, w, h, q int) {
				out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i",
					fmt.Sprintf("testsrc2=size=%dx%d:rate=1", w, h), "-frames:v", "1",
					"-q:v", strconv.Itoa(2+(100-q)/4), "-f", "mjpeg", "-").Output()
				if err == nil {
					writePkt(cam, FlagJPEG, uint32(time.Since(t0).Milliseconds()), out)
				}
			}(cam, w, h, q)
		case "quit":
			for _, p := range procs {
				p.Process.Kill()
			}
			return
		}
	}
}

// splitAnnexB splits the H.264 stream into access units by AUD (NAL type 9).
func splitAnnexB(cam int, r io.Reader, t0 time.Time) {
	br := bufio.NewReaderSize(r, 1<<20)
	var cur bytes.Buffer
	buf := make([]byte, 64*1024)
	var pending []byte
	flush := func(au []byte) {
		if len(au) == 0 {
			return
		}
		var flags byte
		if containsNAL(au, 5) {
			flags |= FlagKey
		}
		writePkt(cam, flags, uint32(time.Since(t0).Milliseconds()), append([]byte(nil), au...))
	}
	for {
		n, err := br.Read(buf)
		if n > 0 {
			pending = append(pending, buf[:n]...)
			for {
				// find the next AUD start code after the beginning
				idx := findAUD(pending, 1)
				if idx < 0 {
					break
				}
				cur.Write(pending[:idx])
				flush(cur.Bytes())
				cur.Reset()
				pending = pending[idx:]
			}
		}
		if err != nil {
			cur.Write(pending)
			flush(cur.Bytes())
			return
		}
	}
}

func findAUD(b []byte, from int) int {
	for i := from; i+4 < len(b); i++ {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 0 && b[i+3] == 1 && b[i+4]&0x1f == 9 {
			return i
		}
	}
	return -1
}

func containsNAL(b []byte, typ byte) bool {
	for i := 0; i+3 < len(b); i++ {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 && b[i+3]&0x1f == typ {
			return true
		}
	}
	return false
}
