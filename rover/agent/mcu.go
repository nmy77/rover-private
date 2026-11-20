package main

import (
	"io"
	"log"
	"math"
	"sync"
	"time"
)

// MCU - STM32 control over UCP. Safety:
//   - the MCU stops the motors by itself when no byte arrives for 500 ms (uart_mutex.c "Communication timeout").
//   - the agent additionally stops when no `drive` command arrives from the dashboard for DriveTimeout.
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
	maxSpeed  float64 // 0..1 speed limit
	ecoFactor float64 // 0.5 in power-saving mode, 1 otherwise

	DriveTimeout time.Duration
	OnReport     func(*Report)

	statMu  sync.Mutex
	lastRx  time.Time
	pongs   int
	crcErrs int
	lastRep *Report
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

// Drive: lin, ang in -1..1 (same convention as the FrodoBots SDK:
// speed = lin*100, angular = -ang*100, exactly like the stock firmware; positive ang = turn left).
func (m *MCU) Drive(lin, ang float64) {
	m.mu.Lock()
	lin = clamp(lin, -1, 1) * m.maxSpeed * m.ecoFactor
	ang = clamp(ang, -1, 1) * math.Max(m.ecoFactor, 0.7) // turning only slightly slower so the rover stays manoeuvrable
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
	drive := time.NewTicker(100 * time.Millisecond) // 10 Hz like the stock firmware (MCU source: "Motor control packet (100ms)")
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

type MCUStatus struct {
	Online  bool    `json:"online"`
	CrcErr  int     `json:"crc_err"`
	Lamp    bool    `json:"lamp"`
	Speed   int16   `json:"cmd_speed"`
	Angular int16   `json:"cmd_ang"`
	MaxSpd  float64 `json:"max_speed"`
	Report  *Report `json:"rep,omitempty"`
}

// Heading - compass heading (degrees) from the MCU report, if fresh.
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
	if !m.lastDrive.IsZero() && time.Since(m.lastDrive) < m.DriveTimeout {
		st.Speed, st.Angular = m.speed, m.angular
	}
	m.mu.Unlock()
	return st
}

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(lo, math.Min(hi, v))
}
