package main

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Modem - Quectel EG25-G, AT port /dev/ttyUSB2 (same as the stock firmware). The data connection
// itself is handled by /usr/bin/quectel.sh + quectel-CM (QMI, interface wwan0), which keep running.
type LTEInfo struct {
	Mode  string `json:"mode"`
	RSSI  int    `json:"rssi"`
	RSRP  int    `json:"rsrp"`
	SINR  int    `json:"sinr"`
	RSRQ  int    `json:"rsrq"`
	Level int    `json:"lvl"` // 0..4
	Oper  string `json:"op,omitempty"`
	RxB   uint64 `json:"rx"` // bytes on wwan0 since the modem came up
	TxB   uint64 `json:"tx"`
}

type Modem struct {
	mu    sync.Mutex
	info  LTEInfo
	Iface string
}

func rsrpLevel(rsrp int) int {
	switch {
	case rsrp == 0:
		return 0
	case rsrp >= -85:
		return 4
	case rsrp >= -95:
		return 3
	case rsrp >= -105:
		return 2
	case rsrp >= -115:
		return 1
	}
	return 0
}

func (m *Modem) Run(port io.ReadWriter, interval time.Duration) {
	go func() {
		sc := bufio.NewScanner(port)
		for {
			for sc.Scan() {
				m.parse(strings.TrimSpace(sc.Text()))
			}
			time.Sleep(time.Second)
			sc = bufio.NewScanner(port)
		}
	}()
	for {
		port.Write([]byte("AT+QCSQ\r"))
		time.Sleep(300 * time.Millisecond)
		port.Write([]byte("AT+COPS?\r"))
		time.Sleep(interval)
	}
}

func (m *Modem) parse(l string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case strings.HasPrefix(l, "+QCSQ:"):
		f := strings.Split(strings.TrimSpace(l[6:]), ",")
		m.info.Mode = strings.Trim(f[0], "\"")
		v := func(i int) int {
			if i < len(f) {
				n, _ := strconv.Atoi(strings.TrimSpace(f[i]))
				return n
			}
			return 0
		}
		if m.info.Mode == "LTE" {
			m.info.RSSI, m.info.RSRP, m.info.SINR, m.info.RSRQ = v(1), v(2), v(3), v(4)
		} else {
			m.info.RSSI, m.info.RSRP, m.info.SINR, m.info.RSRQ = v(1), 0, 0, 0
		}
		m.info.Level = rsrpLevel(m.info.RSRP)
	case strings.HasPrefix(l, "+COPS:"):
		f := strings.Split(l, ",")
		if len(f) >= 3 {
			m.info.Oper = strings.Trim(f[2], "\"")
		}
	}
}

func readU64(p string) uint64 {
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return n
}

func (m *Modem) Get() LTEInfo {
	m.mu.Lock()
	i := m.info
	m.mu.Unlock()
	if m.Iface != "" {
		i.RxB = readU64("/sys/class/net/" + m.Iface + "/statistics/rx_bytes")
		i.TxB = readU64("/sys/class/net/" + m.Iface + "/statistics/tx_bytes")
	}
	return i
}
