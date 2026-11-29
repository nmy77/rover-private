package main

// roveragent - a replacement for /usr/bin/frodobot.bin on the EarthRover Mini+ (RV1106).
//  * motors/IMU/battery: STM32 over UCP on /dev/ttyS0
//  * GPS: LC29H NMEA on /dev/ttyS2
//  * LTE info: Quectel EG25-G AT on /dev/ttyUSB2 (+ wwan0 byte counters)
//  * cameras: helper process camstream (Rockchip MPI, H.264/JPEG) - only on demand
//  * link: wss:// to your own server (no Agora / AWS IoT / chisel)

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

const Version = "1.1.0"

// loadEnvFile loads KEY=VALUE into the environment (optional).
func loadEnvFile(p string) {
	f, err := os.Open(p)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || l[0] == '#' {
			continue
		}
		if i := strings.IndexByte(l, '='); i > 0 {
			k, v := strings.TrimSpace(l[:i]), strings.Trim(strings.TrimSpace(l[i+1:]), `"'`)
			if os.Getenv(k) == "" {
				os.Setenv(k, v)
			}
		}
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	cfg := flag.String("config", "/userdata/rover/agent.env", "configuration file KEY=VALUE")
	sim := flag.Bool("sim", false, "hardware simulation (test on a PC)")
	simcam := flag.Bool("simcam", false, "internal mode: simulated camstream via ffmpeg")
	flag.Parse()
	if *simcam {
		runSimCam()
		return
	}
	loadEnvFile(*cfg)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	id := env("ROVER_ID", "")
	if id == "" {
		if b, err := os.ReadFile("/userdata/device_id"); err == nil {
			id = strings.TrimSpace(string(b))
		} else {
			h, _ := os.Hostname()
			id = h
		}
	}
	server := env("SERVER_URL", "")
	token := env("ROVER_TOKEN", "")
	if server == "" || token == "" {
		log.Fatal("missing SERVER_URL or ROVER_TOKEN (see agent.env)")
	}

	stop := make(chan struct{})
	gps := &GPS{}
	if v, err := strconv.Atoi(env("GPS_FIX_MS", "0")); err == nil {
		gps.FixRate = v
	}
	modem := &Modem{Iface: env("LTE_IFACE", "wwan0")}
	var mcu *MCU

	if *sim {
		s := newSimWorld()
		mcu = NewMCU(s.mcuPort())
		go s.run(gps)
		modem.Iface = ""
		modem.info = LTEInfo{Mode: "LTE", RSRP: -97, RSRQ: -11, SINR: 8, RSSI: -70, Level: 2, Oper: "SIM"}
	} else {
		p, err := openSerial(env("MCU_PORT", "/dev/ttyS0"), 115200)
		if err != nil {
			log.Fatalf("MCU port: %v (is the original frodobot.bin still running?)", err)
		}
		mcu = NewMCU(p)
		if gp, err := openSerial(env("GPS_PORT", "/dev/ttyS2"), 115200); err == nil {
			gps.Configure(gp)
			go gps.Run(gp)
		} else {
			log.Printf("GPS port: %v", err)
		}
		if mp, err := openSerial(env("MODEM_AT_PORT", "/dev/ttyUSB2"), 115200); err == nil {
			go modem.Run(mp, 20*time.Second)
		} else {
			log.Printf("modem AT port: %v", err)
		}
	}
	if v, err := strconv.ParseFloat(env("MAX_SPEED", "1"), 64); err == nil {
		mcu.SetMaxSpeed(v)
	}
	if v, err := strconv.Atoi(env("DRIVE_TIMEOUT_MS", "500")); err == nil {
		mcu.DriveTimeout = time.Duration(v) * time.Millisecond
	}
	compass := &Compass{CalFile: env("NAV_COMPASS_CAL", "/userdata/rover/compass-cal.json")}
	compass.Load()
	nav := NewNav(mcu, gps)
	nav.Compass = compass
	mcu.OnReport = nav.OnReport
	go mcu.Run(stop)

	camCmd := strings.Fields(env("CAMSTREAM_CMD", "/userdata/rover/camstream"))
	if *sim {
		os.Setenv("ECO_FILE", env("ECO_FILE", "/tmp/rover-eco"))
		exe, _ := os.Executable()
		camCmd = []string{exe, "-simcam"}
	}
	cams := &CameraManager{Cmd: camCmd}
	if v, err := strconv.Atoi(env("NAV_GYRO_AXIS", "2")); err == nil {
		nav.GyroAxis = v // 0/1/2 = axis x/y/z, -1 = do not use the gyroscope
	}
	if v, err := strconv.Atoi(env("NAV_LINK_TIMEOUT_S", "15")); err == nil {
		nav.LinkTimeout = time.Duration(v) * time.Second
	}
	if env("NAV_COMPASS_SIGN", "1") == "-1" {
		nav.CompassSign = -1
	}
	if v, err := strconv.ParseFloat(env("NAV_TURN", "0.6"), 64); err == nil {
		nav.TurnMax = clamp(v, 0.2, 1)
	}
	if v, err := strconv.ParseFloat(env("NAV_LOOKAHEAD", "0"), 64); err == nil && v > 0 {
		nav.Look = clamp(v, 0.8, 4) // 0 = automatic from the arrival radius
	}
	if v := env("NAV_TURN_SIGN", ""); v == "1" || v == "-1" {
		if v == "-1" {
			nav.TurnSign = -1
		}
		nav.TurnManual = true // set manually -> do not learn
	}
	nav.CalFile = env("NAV_CAL_FILE", "/userdata/rover/nav-cal.json")
	if *sim {
		nav.CalFile = env("NAV_CAL_FILE", "/tmp/rover-nav-cal.json")
	}
	nav.dbg = env("NAV_GYRO_DEBUG", "0") == "1"
	nav.navdbg = env("NAV_DEBUG", "0") == "1"
	nav.LoadCal()
	go nav.Run()

	link := &Link{
		URL: server, Token: token, ID: id,
		Insecure: env("TLS_INSECURE", "0") == "1",
		MCU:      mcu, GPS: gps, Modem: modem, Cams: cams, Nav: nav,
		EcoFile: env("ECO_FILE", "/userdata/rover/eco"),
	}
	fmt.Printf("roveragent %s id=%s server=%s sim=%v\n", Version, id, server, *sim)
	link.Run()
}

func sysInfo() map[string]any {
	m := map[string]any{}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			m["load"], _ = strconv.ParseFloat(f[0], 64)
		}
	}
	if t := readU64("/sys/class/thermal/thermal_zone0/temp"); t > 0 {
		m["temp"] = float64(t) / 1000
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "MemAvailable:") {
				f := strings.Fields(l)
				if len(f) > 1 {
					kb, _ := strconv.Atoi(f[1])
					m["mem_free_mb"] = kb / 1024
				}
			}
		}
	}
	return m
}
