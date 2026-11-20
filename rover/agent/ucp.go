package main

// UCP = "UART Control Protocol" between the RV1106 (Linux) and the STM32 (RT-Thread) on /dev/ttyS0, 115200 8N1.
// Verified against the behaviour of the stock firmware and the public STM32 sources in
// frodobots-org/earth-rover-mini (Software/STM32/applications/uart_mutex.c, ucp.h).
//
// Frame:  FD FF | len(u16 LE) id(u8) seq(u8) payload... | crc16(u16 LE)
//   - len = length of the UCP message WITHOUT the FD FF prefix and WITHOUT the CRC (4-byte header + payload)
//   - CRC = CRC-16/MODBUS (init 0xFFFF) over FD FF + message, stored little-endian

import (
	"encoding/binary"
	"errors"
)

const (
	UcpKeepAlive   = 0x01 // ping -> pong
	UcpMotorCtl    = 0x02
	UcpImuCalStart = 0x03
	UcpImuCalEnd   = 0x04
	UcpReport      = 0x05 // MCU -> host, periodic (RPM, IMU, battery)
	UcpImuWrite    = 0x06
	UcpMagWrite    = 0x07
	UcpImuMagRead  = 0x08
	UcpOta         = 0x09
	UcpState       = 0x0A
)

var errShort = errors.New("ucp: short")

// crc16 - CRC-16/MODBUS (the table-driven variant used by the firmware gives the same result).
func crc16(data []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

// frame wraps a UCP message (id + payload) into a complete frame.
func frame(id, seq byte, payload []byte) []byte {
	msgLen := 4 + len(payload)
	buf := make([]byte, 2+msgLen+2)
	buf[0], buf[1] = 0xFD, 0xFF
	binary.LittleEndian.PutUint16(buf[2:], uint16(msgLen))
	buf[4] = id
	buf[5] = seq
	copy(buf[6:], payload)
	c := crc16(buf[:2+msgLen])
	binary.LittleEndian.PutUint16(buf[2+msgLen:], c)
	return buf
}

// MotorCtl - identical to the stock firmware motor command: len=0x14
//
//	speed i16, angular i16, front_led i16, back_led i16, version u16 (MUST be 0, otherwise the MCU enters OTA mode!), 6 B reserved
func encodeMotor(seq byte, speed, angular int16, lamp bool) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p[0:], uint16(speed))
	binary.LittleEndian.PutUint16(p[2:], uint16(angular))
	var l uint16
	if lamp {
		l = 1
	}
	binary.LittleEndian.PutUint16(p[4:], l)
	binary.LittleEndian.PutUint16(p[6:], l)
	// p[8:10] version = 0, rest 0
	return frame(UcpMotorCtl, seq, p)
}

func encodePing(seq byte) []byte { return frame(UcpKeepAlive, seq, nil) }

// encodeImuCal: type 1 = magnetometer (compass), 2 = accelerometer/gyro. start=true -> 0x03, false -> 0x04
func encodeImuCal(seq byte, typ byte, start bool) []byte {
	id := byte(UcpImuCalEnd)
	if start {
		id = UcpImuCalStart
	}
	return frame(id, seq, []byte{typ})
}

// Report - message 0x05 from the MCU (offsets inside the UCP message, i.e. counted from len):
//
//	+4 battery %(u16) +6 rpm[4] +14 acc[3] (Q14 = g) +20 gyro[3] (/16.4 = deg/s)
//	+26 mag[3] +32 heading(i16) +34 power(u8) +35 voltage*10(u8) +36 current*100(u16) +38 mcu_version(u16)
type Report struct {
	Battery int        `json:"bat"`
	RPM     [4]int     `json:"rpm"`
	Acc     [3]float64 `json:"acc"`
	Gyro    [3]float64 `json:"gyro"`
	Mag     [3]int     `json:"mag"`
	Heading int        `json:"head"`
	Power   int        `json:"pwr"`
	Voltage float64    `json:"volt"`
	Current float64    `json:"cur"`
	McuVer  int        `json:"mcu"`
}

func i16(b []byte) int { return int(int16(binary.LittleEndian.Uint16(b))) }

func parseReport(m []byte) (*Report, error) {
	if len(m) < 40 {
		return nil, errShort
	}
	r := &Report{}
	r.Battery = int(binary.LittleEndian.Uint16(m[4:]))
	for i := 0; i < 4; i++ {
		r.RPM[i] = i16(m[6+2*i:])
	}
	for i := 0; i < 3; i++ {
		r.Acc[i] = round3(float64(i16(m[14+2*i:])) / 16384.0)
		r.Gyro[i] = round3(float64(i16(m[20+2*i:])) / 16.4)
		r.Mag[i] = i16(m[26+2*i:])
	}
	r.Heading = i16(m[32:])
	r.Power = int(m[34])
	r.Voltage = float64(m[35]) / 10.0
	r.Current = float64(binary.LittleEndian.Uint16(m[36:])) / 100.0
	r.McuVer = int(binary.LittleEndian.Uint16(m[38:]))
	return r, nil
}

func round3(f float64) float64 { return float64(int64(f*1000+copysign(0.5, f))) / 1000 }
func copysign(a, b float64) float64 {
	if b < 0 {
		return -a
	}
	return a
}

// Parser - streaming frame parser for the UART.
type Parser struct{ buf []byte }

// Feed returns complete UCP messages (without FD FF and CRC) that have a valid CRC.
func (p *Parser) Feed(data []byte) (msgs [][]byte, crcErr int) {
	p.buf = append(p.buf, data...)
	for {
		// look for FD FF
		i := 0
		for i+1 < len(p.buf) && !(p.buf[i] == 0xFD && p.buf[i+1] == 0xFF) {
			i++
		}
		p.buf = p.buf[i:]
		if len(p.buf) < 6 {
			return
		}
		l := int(binary.LittleEndian.Uint16(p.buf[2:]))
		if l < 4 || l > 512 {
			p.buf = p.buf[1:]
			continue
		}
		total := 2 + l + 2
		if len(p.buf) < total {
			return
		}
		c := binary.LittleEndian.Uint16(p.buf[2+l:])
		if crc16(p.buf[:2+l]) != c {
			crcErr++
			p.buf = p.buf[1:]
			continue
		}
		m := make([]byte, l)
		copy(m, p.buf[2:2+l])
		msgs = append(msgs, m)
		p.buf = p.buf[total:]
	}
}
