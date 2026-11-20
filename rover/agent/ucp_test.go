package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// Table-driven CRC exactly as used by the stock firmware (classic Modbus hi/lo tables).
func fwCRC(b []byte) uint16 {
	var hi, lo [256]byte
	// generate the classic Modbus tables
	for i := 0; i < 256; i++ {
		c := uint16(i)
		for k := 0; k < 8; k++ {
			if c&1 != 0 {
				c = (c >> 1) ^ 0xA001
			} else {
				c >>= 1
			}
		}
		hi[i] = byte(c)      // auchCRCHi (starts with 00 C1 81 40)
		lo[i] = byte(c >> 8) // auchCRCLo (starts with 00 C0 C1 01)
	}
	u8, u4 := uint(0xff), uint(0xff)
	var idx uint
	for _, x := range b {
		idx = u8 ^ uint(x)
		u8 = uint(hi[idx]) ^ u4
		u4 = uint(lo[idx])
	}
	return uint16(u8) | uint16(u4)<<8
}

func TestTablesMatchFirmware(t *testing.T) {
	// first table bytes as found in the stock firmware
	var hi0 [4]byte
	for i := 0; i < 4; i++ {
		c := uint16(i)
		for k := 0; k < 8; k++ {
			if c&1 != 0 {
				c = (c >> 1) ^ 0xA001
			} else {
				c >>= 1
			}
		}
		hi0[i] = byte(c)
	}
	if !bytes.Equal(hi0[:], []byte{0x00, 0xC1, 0x81, 0x40}) {
		t.Fatalf("hi table %x", hi0)
	}
}

func TestCRCMatchesFirmwareAlgo(t *testing.T) {
	for _, s := range [][]byte{{0xfd, 0xff, 4, 0, 1, 0}, encodeMotor(7, 100, -50, true)[:22], []byte("hello rover")} {
		if a, b := crc16(s), fwCRC(s); a != b {
			t.Fatalf("crc mismatch %x vs %x", a, b)
		}
	}
}

func TestMotorFrameLayout(t *testing.T) {
	f := encodeMotor(3, 100, -100, true)
	if len(f) != 2+20+2 {
		t.Fatalf("len %d", len(f))
	}
	if f[0] != 0xfd || f[1] != 0xff || f[2] != 0x14 || f[3] != 0 || f[4] != 2 || f[5] != 3 {
		t.Fatalf("hdr % x", f[:6])
	}
	if int16(binary.LittleEndian.Uint16(f[6:])) != 100 || int16(binary.LittleEndian.Uint16(f[8:])) != -100 {
		t.Fatal("speed/angular")
	}
	if f[10] != 1 || f[12] != 1 || f[14] != 0 || f[15] != 0 {
		t.Fatalf("lamp/version % x", f[10:16])
	}
	var p Parser
	msgs, bad := p.Feed(append([]byte{0x00, 0x13}, f...))
	if bad != 0 || len(msgs) != 1 || msgs[0][2] != UcpMotorCtl {
		t.Fatalf("parse %v %d", msgs, bad)
	}
}

func TestReportParse(t *testing.T) {
	m := make([]byte, 40)
	binary.LittleEndian.PutUint16(m[0:], 40)
	m[2] = UcpReport
	binary.LittleEndian.PutUint16(m[4:], 87)
	binary.LittleEndian.PutUint16(m[18:], uint16(16384))
	m[35] = 118
	f := frame(UcpReport, 0, m[4:])
	var p Parser
	// byte by byte
	var got [][]byte
	for _, b := range f {
		ms, _ := p.Feed([]byte{b})
		got = append(got, ms...)
	}
	if len(got) != 1 {
		t.Fatal("no msg")
	}
	r, err := parseReport(got[0])
	if err != nil || r.Battery != 87 || r.Acc[2] != 1 || r.Voltage != 11.8 {
		t.Fatalf("%+v %v", r, err)
	}
}
