package main

import (
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Link - outbound WebSocket (wss) connection from the rover to YOUR OWN server. Works over CGNAT
// LTE, the rovers need no public IP. No Agora, no AWS IoT, no chisel tunnel to the manufacturer.
type Link struct {
	URL      string
	Token    string
	ID       string
	Insecure bool

	MCU   *MCU
	GPS   *GPS
	Modem *Modem
	Cams  *CameraManager
	Nav   *Nav

	telEvery time.Duration
	EcoFile  string
	eco      bool
	telReq   time.Duration // telemetry requested by the dashboard (outside eco)

	mu         sync.Mutex
	conn       *websocket.Conn
	ctrlQ      chan []byte
	audQ       chan []byte
	vidQ       chan []byte
	waitKey    [2]bool
	started    time.Time
	wsTx, wsRx uint64
	lastVidLog time.Time
}

func (l *Link) Run() {
	l.started = time.Now()
	l.telEvery = time.Second
	l.telReq = time.Second
	if l.EcoFile != "" {
		if _, err := os.Stat(l.EcoFile); err == nil {
			l.setEco(true, false)
		}
	}
	l.Cams.Out = l.onVideo
	backoff := time.Second
	for {
		err := l.session()
		log.Printf("link down: %v", err)
		// safety + data saving: on a link loss stop the motors and cameras
		// (a running waypoint mission continues until NAV_LINK_TIMEOUT_S elapses)
		l.Nav.SetLink(false)
		l.MCU.Stop()
		l.Cams.StopAll()
		time.Sleep(backoff)
		if backoff < 30*time.Second {
			backoff *= 2
		}
		if err == nil {
			backoff = time.Second
		}
	}
}

func (l *Link) session() error {
	u, err := url.Parse(l.URL)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("id", l.ID)
	u.RawQuery = q.Encode()
	d := websocket.Dialer{
		HandshakeTimeout:  15 * time.Second,
		EnableCompression: false,
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: l.Insecure},
		Proxy:             http.ProxyFromEnvironment,
	}
	h := http.Header{}
	h.Set("Authorization", "Bearer "+l.Token)
	c, _, err := d.Dial(u.String(), h)
	if err != nil {
		return err
	}
	log.Printf("link up: %s", u.Host)
	l.Nav.SetLink(true)
	l.mu.Lock()
	l.conn = c
	l.ctrlQ = make(chan []byte, 64)
	l.audQ = make(chan []byte, 50)
	l.vidQ = make(chan []byte, 24)
	l.mu.Unlock()
	done := make(chan struct{})
	defer func() {
		close(done)
		c.Close()
		l.mu.Lock()
		l.conn = nil
		l.mu.Unlock()
	}()

	l.sendJSON(map[string]any{"t": "hello", "id": l.ID, "ver": Version})
	go l.writer(c, done)
	go l.telemetryLoop(done)

	c.SetReadLimit(1 << 16)
	c.SetReadDeadline(time.Now().Add(l.readTimeout()))
	c.SetPongHandler(func(string) error { c.SetReadDeadline(time.Now().Add(l.readTimeout())); return nil })
	for {
		typ, msg, err := c.ReadMessage()
		if err != nil {
			return err
		}
		l.mu.Lock()
		l.wsRx += uint64(len(msg))
		l.mu.Unlock()
		c.SetReadDeadline(time.Now().Add(l.readTimeout()))
		if typ == websocket.BinaryMessage {
			// 0x10 = audio from the dashboard to the speaker: [0x10 flags rsv rsv | ts u32 | opus]
			if len(msg) > 8 && msg[0] == 0x10 {
				l.Cams.SpeakerAudio(msg[8:])
			}
			// 0x20 = RTK corrections (RTCM3) forwarded by the server -> GPS receiver
			if len(msg) > 1 && msg[0] == 0x20 {
				l.GPS.WriteRTCM(msg[1:])
			}
			continue
		}
		l.handle(msg)
	}
}

func (l *Link) writer(c *websocket.Conn, done chan struct{}) {
	ping := time.NewTicker(5 * time.Second)
	defer ping.Stop()
	lastPing := time.Now()
	write := func(typ int, b []byte) bool {
		c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := c.WriteMessage(typ, b); err != nil {
			c.Close()
			return false
		}
		l.mu.Lock()
		l.wsTx += uint64(len(b))
		l.mu.Unlock()
		return true
	}
	for {
		// control messages take priority over video
		select {
		case b := <-l.ctrlQ:
			if !write(websocket.TextMessage, b) {
				return
			}
			continue
		default:
		}
		select {
		case b := <-l.audQ:
			if !write(websocket.BinaryMessage, b) {
				return
			}
			continue
		default:
		}
		select {
		case b := <-l.audQ:
			if !write(websocket.BinaryMessage, b) {
				return
			}
		case <-done:
			return
		case <-ping.C:
			if time.Since(lastPing) < l.pingEvery() {
				continue
			}
			lastPing = time.Now()
			c.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case b := <-l.ctrlQ:
			if !write(websocket.TextMessage, b) {
				return
			}
		case b := <-l.vidQ:
			if !write(websocket.BinaryMessage, b) {
				return
			}
		}
	}
}

func (l *Link) sendToast(msg string) {
	l.sendJSON(map[string]any{"t": "err", "msg": msg})
}

func (l *Link) sendJSON(v any) {
	b, _ := json.Marshal(v)
	l.mu.Lock()
	q := l.ctrlQ
	l.mu.Unlock()
	if q == nil {
		return
	}
	select {
	case q <- b:
	default:
	}
}

// onVideo: on a saturated LTE uplink it drops frames until the next keyframe (no smeared P-frames).
func (l *Link) onVideo(p Packet) {
	if p.Cam == CamAudio {
		b := make([]byte, 8+len(p.Data))
		b[0] = CamAudio
		b[1] = p.Flags
		binary.BigEndian.PutUint32(b[4:], p.PTS)
		copy(b[8:], p.Data)
		l.mu.Lock()
		q := l.audQ
		l.mu.Unlock()
		if q != nil {
			select {
			case q <- b:
			default: // saturated - audio is dropped rather than letting latency grow
			}
		}
		return
	}
	l.mu.Lock()
	q := l.vidQ
	if q == nil {
		l.mu.Unlock()
		return
	}
	isKey := p.Flags&(FlagKey|FlagJPEG) != 0
	if l.waitKey[p.Cam] && !isKey {
		l.mu.Unlock()
		l.Cams.AddDrop(p.Cam)
		return
	}
	l.mu.Unlock()
	b := make([]byte, 8+len(p.Data))
	b[0] = byte(p.Cam)
	b[1] = p.Flags
	binary.BigEndian.PutUint32(b[4:], p.PTS)
	copy(b[8:], p.Data)
	select {
	case q <- b:
		l.mu.Lock()
		if isKey {
			l.waitKey[p.Cam] = false
		}
		l.mu.Unlock()
	default:
		l.mu.Lock()
		l.waitKey[p.Cam] = true
		l.mu.Unlock()
		l.Cams.AddDrop(p.Cam)
		l.Cams.RequestIDR(p.Cam)
	}
	if p.Flags&FlagJPEG != 0 {
		l.Cams.AfterSnap()
	}
}

func (l *Link) telemetryLoop(done chan struct{}) {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		l.mu.Lock()
		every := l.telEvery
		l.mu.Unlock()
		if time.Since(last) >= every { // the interval can change at any time (eco)
			last = time.Now()
			l.sendTel()
		}
	}
}

func (l *Link) sendTel() {
	l.mu.Lock()
	tx, rx := l.wsTx, l.wsRx
	l.mu.Unlock()
	if time.Since(l.lastVidLog) > 10*time.Second {
		l.lastVidLog = time.Now()
		for n, c := range l.Cams.Stats() {
			if c.On {
				log.Printf("video %s %dx%d frames %d bytes %d drops %d", n, c.W, c.H, c.Frames, c.Bytes, c.Drops)
			}
		}
	}
	l.sendJSON(map[string]any{
		"t":     "tel",
		"ts":    time.Now().UnixMilli(),
		"up":    int(time.Since(l.started).Seconds()),
		"mcu":   l.MCU.Status(),
		"gps":   l.GPS.Get(),
		"lte":   l.Modem.Get(),
		"cams":  l.Cams.Stats(),
		"audio": l.Cams.Audio(),
		"nav":   l.Nav.Status(),
		"eco":   l.ecoOn(),
		"ws":    map[string]uint64{"tx": tx, "rx": rx},
		"sys":   sysInfo(),
	})
}

type cmdMsg struct {
	T      string       `json:"t"`
	Lin    float64      `json:"lin"`
	Ang    float64      `json:"ang"`
	On     bool         `json:"on"`
	V      float64      `json:"v"`
	Cam    string       `json:"cam"`
	W      int          `json:"w"`
	H      int          `json:"h"`
	FPS    int          `json:"fps"`
	Kbps   int          `json:"kbps"`
	Q      int          `json:"q"`
	Hz     float64      `json:"hz"`
	Type   int          `json:"type"`
	Start  bool         `json:"start"`
	Cmd    string       `json:"cmd"`
	Wps    [][2]float64 `json:"wps"`
	Speed  float64      `json:"speed"`
	Radius float64      `json:"radius"`
}

func (l *Link) handle(raw []byte) {
	var m cmdMsg
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	ci := camIndex(m.Cam)
	switch m.T {
	case "drive":
		if l.Nav.Running() {
			l.Nav.Pause("manual override")
		}
		l.MCU.Drive(m.Lin, m.Ang)
	case "stop":
		if !l.Nav.Running() { // soft stop (releasing the joystick, auto-off) does not cancel the mission
			l.MCU.Stop()
		}
	case "estop":
		l.Nav.Pause("STOP")
		l.MCU.Stop()
	case "nav":
		switch m.Cmd {
		case "start":
			if len(m.Wps) == 0 {
				l.sendJSON(map[string]any{"t": "err", "msg": "route is empty"})
				return
			}
			l.Nav.Start(m.Wps, m.Speed, m.Radius)
		case "pause":
			l.Nav.Pause("pause")
			l.MCU.Stop()
		case "resume":
			l.Nav.Resume()
		case "abort":
			l.Nav.Abort()
			l.MCU.Stop()
		}
	case "lamp":
		l.MCU.SetLamp(m.On)
	case "maxspeed":
		l.MCU.SetMaxSpeed(m.V)
	case "cam":
		if ci < 0 {
			return
		}
		if !m.On {
			log.Printf("cmd cam %s off", m.Cam)
			l.Cams.Stop(ci)
			break
		}
		log.Printf("cmd cam %s on %dx%d@%d %dkbps", m.Cam, m.W, m.H, m.FPS, m.Kbps)
		s := CamSettings{W: m.W, H: m.H, FPS: m.FPS, Kbps: m.Kbps}
		if s.W == 0 {
			s.W, s.H = 640, 360
		}
		if s.FPS == 0 {
			s.FPS = 10
		}
		if s.Kbps == 0 {
			s.Kbps = 400
		}
		if l.ecoOn() { // power saving: only the lowest resolution
			s = ecoCam
		}
		l.mu.Lock()
		l.waitKey[ci] = true
		l.mu.Unlock()
		if err := l.Cams.Start(ci, s); err != nil {
			l.sendJSON(map[string]any{"t": "err", "msg": "cam: " + err.Error()})
		}
	case "eco":
		l.setEco(m.On, true)
	case "spk":
		if l.ecoOn() && m.On {
			l.sendJSON(map[string]any{"t": "err", "msg": "audio is not available in power-saving mode"})
			return
		}
		log.Printf("cmd speaker on=%v vol=%v", m.On, m.V)
		if err := l.Cams.SetSpeaker(m.On, int(m.V)); err != nil {
			l.sendJSON(map[string]any{"t": "err", "msg": "speaker: " + err.Error()})
		}
	case "mic":
		if l.ecoOn() && m.On {
			l.sendJSON(map[string]any{"t": "err", "msg": "audio is not available in power-saving mode"})
			return
		}
		log.Printf("cmd mic on=%v vol=%v", m.On, m.V)
		if err := l.Cams.SetMic(m.On, int(m.V)); err != nil {
			l.sendJSON(map[string]any{"t": "err", "msg": "microphone: " + err.Error()})
		}
	case "idr":
		if ci >= 0 {
			l.Cams.RequestIDR(ci)
		}
	case "snap":
		if ci < 0 {
			return
		}
		if m.W == 0 {
			m.W, m.H = 1280, 720
		}
		if m.Q == 0 {
			m.Q = 70
		}
		if l.ecoOn() {
			m.W, m.H, m.Q = 320, 180, 60
		}
		if err := l.Cams.Snapshot(ci, m.W, m.H, m.Q); err != nil {
			l.sendJSON(map[string]any{"t": "err", "msg": "snap: " + err.Error()})
		}
	case "tel":
		if m.Hz > 0 {
			d := time.Duration(float64(time.Second) / m.Hz)
			if d < 100*time.Millisecond {
				d = 100 * time.Millisecond
			}
			l.mu.Lock()
			l.telReq = d
			if !l.eco {
				l.telEvery = d
			}
			l.mu.Unlock()
		}
	case "imucal":
		// compass calibration is computed in the agent (not by a command to the MCU)
		if l.Nav != nil && l.Nav.Compass != nil {
			if m.Start {
				l.Nav.Compass.Start()
				l.sendToast("Compass calibration running - turn the rover around 1-2 full turns, then press End")
			} else {
				ok, msg := l.Nav.Compass.End()
				if ok {
					l.Nav.ResetOff() // new calibration = new reference, drop the old north offset
					l.sendToast("Compass calibrated - the next drive will go straight for a moment (aligning to north)")
				} else {
					l.sendToast("Compass calibration failed: " + msg)
				}
			}
		}
	case "sys":
		switch m.Cmd {
		case "reboot":
			l.MCU.Stop()
			go func() { time.Sleep(time.Second); exec.Command("reboot").Run() }()
		case "restart-agent":
			go func() { time.Sleep(500 * time.Millisecond); os.Exit(0) }()
		}
	}
}

// ---------------- power saving ----------------

var ecoCam = CamSettings{W: 320, H: 180, FPS: 5, Kbps: 120}

const ecoTel = time.Minute

func (l *Link) ecoOn() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.eco
}

func (l *Link) pingEvery() time.Duration {
	if l.ecoOn() {
		return 110 * time.Second // fewer LTE radio wake-ups
	}
	return 25 * time.Second
}

func (l *Link) readTimeout() time.Duration {
	if l.ecoOn() {
		return 5 * time.Minute
	}
	return 75 * time.Second
}

// setEco turns the power-saving mode on/off: telemetry 1x/min, half speed,
// cameras only 320x180@5 fps, no audio, less frequent ping. The state is remembered in EcoFile.
func (l *Link) setEco(on, announce bool) {
	l.mu.Lock()
	l.eco = on
	if on {
		l.telEvery = ecoTel
	} else {
		l.telEvery = l.telReq
	}
	l.mu.Unlock()
	l.MCU.SetEco(on)
	if l.EcoFile != "" {
		if on {
			os.WriteFile(l.EcoFile, []byte("1\n"), 0644)
		} else {
			os.Remove(l.EcoFile)
		}
	}
	log.Printf("power saving: %v", on)
	if on {
		l.Cams.SetMic(false, 0)
		l.Cams.SetSpeaker(false, 0)
		for i, st := range l.Cams.Stats() {
			if st.On && (st.W != ecoCam.W || st.FPS != ecoCam.FPS || st.Kbps != ecoCam.Kbps) {
				ci := camIndex(i)
				l.mu.Lock()
				l.waitKey[ci] = true
				l.mu.Unlock()
				l.Cams.Start(ci, ecoCam)
			}
		}
	}
	if announce { // immediate telemetry so the dashboard sees the change at once
		l.sendTel()
	}
}
