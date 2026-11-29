package main

import (
	"io"
	"log"
	"math"
	"sync"
	"time"
)

// MCU - controlling the STM32 over UCP. Safety:
//   - the MCU stops the motors itself if no byte arrives for 500 ms (uart_mutex.c "Communication timeout").
//   - the agent additionally stops if no `drive` command arrives from the dashboard for longer than DriveTimeout.
type MCU struct {
	port io.ReadWriter
	wmu  sync.Mutex
	seq  byte

	mu        sync.Mutex
	speed     int16
	angular   int16
	lamp      bool
	lastDrive time.Time
	moving    bool
	maxSpeed  float64 // 0..1 speed cap
	ecoFactor float64 // 0.5 in power-saving mode, otherwise 1

	DriveTimeout time.Duration
	OnReport     func(*Report)

	statMu   sync.Mutex
	lastRx   time.Time
	pongs    int
	crcErrs  int
	lastRep  *Report
	chgMu    sync.Mutex
	chgSmp   []chgSample
	charging bool
}

func NewMCU(port io.ReadWriter) *MCU {
	return &MCU{port: port, DriveTimeout: 500 * time.Millisecond, maxSpeed: 1, ecoFactor: 1}
}

func (m *MCU) write(b []byte) {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	if _, err := m.port.Write(b); err != nil {
		log.Printf("mcu write: %v", err)
	}
}

func (m *MCU) nextSeq() byte { m.seq++; return m.seq }

func (m *MCU) sendMotor(speed, ang int16, lamp bool) {
	m.wmu.Lock()
	s := m.nextSeq()
	m.wmu.Unlock()
	m.write(encodeMotor(s, speed, ang, lamp))
}

// Drive: lin, ang in the range -1..1 (the same convention as the Frodobots SDK / Agora RTM:
// speed = lin*100, angular = -ang*100 -> exactly like Agora::OnRtmData -> DriverX::OnNotify(0x19)).
func (m *MCU) Drive(lin, ang float64) {
	m.mu.Lock()
	lin = clamp(lin, -1, 1) * m.maxSpeed * m.ecoFactor
	ang = clamp(ang, -1, 1) * math.Max(m.ecoFactor, 0.7) // turning only slightly slower, so it can still manoeuvre
	m.speed = int16(math.Round(lin * 100))
	m.angular = int16(math.Round(-ang * 100))
	m.lastDrive = time.Now()
	m.mu.Unlock()
}

func (m *MCU) Stop() {
	m.mu.Lock()
	m.speed, m.angular = 0, 0
	m.lastDrive = time.Time{}
	m.mu.Unlock()
}

// DriveKick: a short breakaway impulse to overcome static friction. Unlike Drive it BYPASSES the
// max-speed cap for the forward component (uses at least 0.85), so the rover breaks free even with
// a low cap. Called only for ~0.5 s when the wheels are stopped despite a command.
func (m *MCU) DriveKick(lin, ang float64) {
	m.mu.Lock()
	lin = clamp(lin, -1, 1) * math.Max(m.maxSpeed, 0.85) * m.ecoFactor
	ang = clamp(ang, -1, 1) * math.Max(m.ecoFactor, 0.7)
	m.speed = int16(math.Round(lin * 100))
	m.angular = int16(math.Round(-ang * 100))
	m.lastDrive = time.Now()
	m.mu.Unlock()
}

func (m *MCU) SetLamp(on bool) {
	m.mu.Lock()
	m.lamp = on
	sp, an := m.speed, m.angular
	if time.Since(m.lastDrive) > m.DriveTimeout {
		sp, an = 0, 0
	}
	m.mu.Unlock()
	m.sendMotor(sp, an, on)
}

func (m *MCU) SetEco(on bool) {
	m.mu.Lock()
	m.ecoFactor = 1
	if on {
		m.ecoFactor = 0.5
	}
	m.mu.Unlock()
}

func (m *MCU) SetMaxSpeed(v float64) {
	m.mu.Lock()
	m.maxSpeed = clamp(v, 0.05, 1)
	m.mu.Unlock()
}

func (m *MCU) ImuCalibrate(typ byte, start bool) {
	m.wmu.Lock()
	s := m.nextSeq()
	m.wmu.Unlock()
	m.write(encodeImuCal(s, typ, start))
}

func (m *MCU) Run(stop <-chan struct{}) {
	go m.readLoop(stop)
	drive := time.NewTicker(100 * time.Millisecond) // 10 Hz like the original (MCU comment: "Motor control packet (100ms)")
	ping := time.NewTicker(1 * time.Second)
	defer drive.Stop()
	defer ping.Stop()
	zeroLeft := 0
	for {
		select {
		case <-stop:
			m.sendMotor(0, 0, false)
			return
		case <-ping.C:
			m.wmu.Lock()
			s := m.nextSeq()
			m.wmu.Unlock()
			m.write(encodePing(s))
		case <-drive.C:
			m.mu.Lock()
			active := !m.lastDrive.IsZero() && time.Since(m.lastDrive) < m.DriveTimeout
			sp, an, lamp := m.speed, m.angular, m.lamp
			if !active {
				if m.moving {
					zeroLeft = 3
				}
				m.moving = false
				sp, an = 0, 0
			} else {
				m.moving = sp != 0 || an != 0
			}
			m.mu.Unlock()
			if active {
				m.sendMotor(sp, an, lamp)
			} else if zeroLeft > 0 {
				zeroLeft--
				m.sendMotor(0, 0, lamp)
			}
		}
	}
}

func (m *MCU) readLoop(stop <-chan struct{}) {
	var p Parser
	buf := make([]byte, 512)
	for {
		select {
		case <-stop:
			return
		default:
		}
		n, err := m.port.Read(buf)
		if err != nil && err != io.EOF {
			log.Printf("mcu read: %v", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if n == 0 {
			continue
		}
		msgs, bad := p.Feed(buf[:n])
		m.statMu.Lock()
		m.crcErrs += bad
		if len(msgs) > 0 {
			m.lastRx = time.Now()
		}
		m.statMu.Unlock()
		for _, msg := range msgs {
			switch msg[2] {
			case UcpKeepAlive:
				m.statMu.Lock()
				m.pongs++
				m.statMu.Unlock()
			case UcpReport:
				if r, err := parseReport(msg); err == nil {
					m.statMu.Lock()
					m.lastRep = r
					m.statMu.Unlock()
					m.updateCharge(r.Battery)
					if m.OnReport != nil {
						m.OnReport(r)
					}
				}
			case UcpImuCalStart, UcpImuCalEnd:
				log.Printf("imu cal ack: % x", msg)
			}
		}
	}
}

type chgSample struct {
	t time.Time
	b int
}

// updateCharge - detects charging from the battery-percentage trend (rising = charging).
// The rover has no system-level charging signal, only the percentage from the MCU.
func (m *MCU) updateCharge(bat int) {
	if bat <= 0 || bat > 100 {
		return
	}
	m.chgMu.Lock()
	defer m.chgMu.Unlock()
	now := time.Now()
	m.chgSmp = append(m.chgSmp, chgSample{now, bat})
	for len(m.chgSmp) > 1 && now.Sub(m.chgSmp[0].t) > 180*time.Second {
		m.chgSmp = m.chgSmp[1:]
	}
	for _, sm := range m.chgSmp {
		if now.Sub(sm.t) >= 50*time.Second {
			if bat-sm.b >= 1 {
				m.charging = true
			} else if bat-sm.b <= -1 {
				m.charging = false
			}
			break
		}
	}
}

type MCUStatus struct {
	Online   bool    `json:"online"`
	CrcErr   int     `json:"crc_err"`
	Lamp     bool    `json:"lamp"`
	Speed    int16   `json:"cmd_speed"`
	Angular  int16   `json:"cmd_ang"`
	MaxSpd   float64 `json:"max_speed"`
	Report   *Report `json:"rep,omitempty"`
	Charging bool    `json:"charging"`
}

// Heading - compass from the MCU report (deg), if fresh.
func (m *MCU) Heading() (int, bool) {
	m.statMu.Lock()
	defer m.statMu.Unlock()
	if m.lastRep == nil || time.Since(m.lastRx) > time.Second {
		return 0, false
	}
	return m.lastRep.Heading, true
}

func (m *MCU) Status() MCUStatus {
	m.statMu.Lock()
	st := MCUStatus{Online: time.Since(m.lastRx) < 3*time.Second, CrcErr: m.crcErrs, Report: m.lastRep}
	m.statMu.Unlock()
	m.mu.Lock()
	st.Lamp, st.MaxSpd = m.lamp, m.maxSpeed
	m.chgMu.Lock()
	st.Charging = m.charging
	m.chgMu.Unlock()
	if !m.lastDrive.IsZero() && time.Since(m.lastDrive) < m.DriveTimeout {
		st.Speed, st.Angular = m.speed, m.angular
	}
	m.mu.Unlock()
	return st
}

// Cmd - the command currently being sent to the motors (raw values: speed = lin*100, angular = -ang*100; positive angular = right).
func (m *MCU) Cmd() (int16, int16) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastDrive.IsZero() || time.Since(m.lastDrive) >= m.DriveTimeout {
		return 0, 0
	}
	return m.speed, m.angular
}

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(lo, math.Min(hi, v))
}
