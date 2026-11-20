package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Cameras and audio: a single helper process `camstream` (C, Rockchip MPI) serves both cameras and
// the audio path, because rockit/MPI is effectively "one process = one owner of ISP/VENC/AI/AO".
// It is started only when something is switched on and exits when everything is off -> 0 CPU, 0 data.
//
// stdin  (text):  start <cam> <w> <h> <fps> <kbps> | stop <cam> | idr <cam> | snap <cam> <w> <h> <q> | quit
// stdout (bin) :  0xA5 cam flags rsv | pts_ms u32 BE | len u32 BE | payload
//                 flags: bit0 = keyframe, bit1 = JPEG snapshot

const (
	FlagKey  = 1
	FlagJPEG = 2
	FlagOpus = 4 // microphone audio (cam = 2)
)

const CamAudio = 2

var camNames = []string{"front", "rear"}

func camIndex(name string) int {
	for i, n := range camNames {
		if n == name {
			return i
		}
	}
	return -1
}

type CamSettings struct {
	On   bool `json:"on"`
	W    int  `json:"w"`
	H    int  `json:"h"`
	FPS  int  `json:"fps"`
	Kbps int  `json:"kbps"`
}

type CamStat struct {
	CamSettings
	Bytes  uint64 `json:"bytes"`
	Frames uint64 `json:"frames"`
	Drops  uint64 `json:"drops"`
}

type Packet struct {
	Cam   int
	Flags byte
	PTS   uint32
	Data  []byte
}

type AudioState struct {
	Spk    bool   `json:"spk"`
	SpkVol int    `json:"spk_vol"`
	Mic    bool   `json:"mic"`
	MicVol int    `json:"mic_vol"`
	MicKB  uint64 `json:"mic_bytes"`
	SpkKB  uint64 `json:"spk_bytes"`
}

type CameraManager struct {
	Cmd   []string // camstream command line
	Out   func(Packet)
	audio AudioState

	mu          sync.Mutex
	proc        *exec.Cmd
	stdin       io.WriteCloser
	cams        [2]CamStat
	snapPending [2]bool
}

func (c *CameraManager) ensureProc() error {
	if c.proc != nil {
		return nil
	}
	cmd := exec.Command(c.Cmd[0], c.Cmd[1:]...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	log.Printf("camstream started pid %d", cmd.Process.Pid)
	c.proc, c.stdin = cmd, in
	go c.readLoop(cmd, out)
	return nil
}

func (c *CameraManager) readLoop(cmd *exec.Cmd, out io.Reader) {
	r := bufio.NewReaderSize(out, 256*1024)
	hdr := make([]byte, 12)
	skipped := 0
	for {
		// resynchronise on the 0xA5 magic byte
		b, err := r.ReadByte()
		if err != nil {
			break
		}
		if b != 0xA5 {
			skipped++
			continue
		}
		if skipped > 0 {
			log.Printf("camstream: skipped %d bytes outside a frame", skipped)
			skipped = 0
		}
		hdr[0] = b
		if _, err := io.ReadFull(r, hdr[1:]); err != nil {
			break
		}
		if hdr[1] > CamAudio || hdr[3] != 0 {
			continue
		}
		n := binary.BigEndian.Uint32(hdr[8:])
		if n == 0 || n > 4<<20 {
			log.Printf("camstream: bad length %d, resync", n)
			continue
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(r, data); err != nil {
			break
		}
		p := Packet{Cam: int(hdr[1]), Flags: hdr[2], PTS: binary.BigEndian.Uint32(hdr[4:]), Data: data}
		if p.Cam == CamAudio {
			c.mu.Lock()
			c.audio.MicKB += uint64(n)
			c.mu.Unlock()
			if c.Out != nil {
				c.Out(p)
			}
			continue
		}
		c.mu.Lock()
		c.cams[p.Cam].Frames++
		c.cams[p.Cam].Bytes += uint64(n)
		if p.Flags&FlagJPEG != 0 {
			c.snapPending[p.Cam] = false
		}
		c.mu.Unlock()
		if c.Out != nil {
			c.Out(p)
		}
	}
	err := cmd.Wait()
	log.Printf("camstream exited: %v", err)
	c.mu.Lock()
	if c.proc == cmd {
		c.proc, c.stdin = nil, nil
		for i := range c.cams {
			c.cams[i].On = false
			c.snapPending[i] = false
		}
		c.audio.Spk, c.audio.Mic = false, false
	}
	c.mu.Unlock()
}

func (c *CameraManager) send(line string) error {
	if c.stdin == nil {
		return fmt.Errorf("camstream not running")
	}
	_, err := io.WriteString(c.stdin, line+"\n")
	return err
}

func (c *CameraManager) Start(cam int, s CamSettings) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureProc(); err != nil {
		return err
	}
	if c.cams[cam].On {
		c.send(fmt.Sprintf("stop %d", cam))
	}
	s.On = true
	c.cams[cam].CamSettings = s
	return c.send(fmt.Sprintf("start %d %d %d %d %d", cam, s.W, s.H, s.FPS, s.Kbps))
}

func (c *CameraManager) Stop(cam int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proc == nil {
		return
	}
	c.cams[cam].On = false
	c.send(fmt.Sprintf("stop %d", cam))
	c.maybeQuit()
}

func (c *CameraManager) maybeQuit() {
	if c.audio.Spk || c.audio.Mic {
		return
	}
	for i := range c.cams {
		if c.cams[i].On || c.snapPending[i] {
			return
		}
	}
	if c.proc == nil {
		return
	}
	p := c.proc
	c.send("quit")
	go func() {
		time.Sleep(3 * time.Second)
		c.mu.Lock()
		still := c.proc == p
		c.mu.Unlock()
		if still {
			p.Process.Signal(syscall.SIGKILL)
		}
	}()
}

func (c *CameraManager) StopAll() {
	c.SetMic(false, 0)
	c.SetSpeaker(false, 0)
	for i := range c.cams {
		c.Stop(i)
	}
}

// ---------------- audio ----------------

func (c *CameraManager) SetSpeaker(on bool, vol int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if vol <= 0 || vol > 100 {
		vol = 100
	}
	if !on {
		if c.proc != nil && c.audio.Spk {
			c.send("spk 0 0")
		}
		c.audio.Spk = false
		c.maybeQuit()
		return nil
	}
	if err := c.ensureProc(); err != nil {
		return err
	}
	if c.audio.Spk {
		c.audio.SpkVol = vol
		return c.send(fmt.Sprintf("spkvol %d", vol))
	}
	c.audio.Spk, c.audio.SpkVol = true, vol
	return c.send(fmt.Sprintf("spk 1 %d", vol))
}

func (c *CameraManager) SetMic(on bool, vol int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if vol <= 0 || vol > 100 {
		vol = 100
	}
	if !on {
		if c.proc != nil && c.audio.Mic {
			c.send("mic 0 0 0")
		}
		c.audio.Mic = false
		c.maybeQuit()
		return nil
	}
	if err := c.ensureProc(); err != nil {
		return err
	}
	if c.audio.Mic {
		c.audio.MicVol = vol
		return c.send(fmt.Sprintf("micvol %d", vol))
	}
	c.audio.Mic, c.audio.MicVol = true, vol
	return c.send(fmt.Sprintf("mic 1 %d 24", vol))
}

// SpeakerAudio - forwards one Opus packet from the dashboard to the speaker.
func (c *CameraManager) SpeakerAudio(data []byte) {
	if len(data) == 0 || len(data) > 1500 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proc == nil || !c.audio.Spk || c.stdin == nil {
		return
	}
	c.audio.SpkKB += uint64(len(data))
	io.WriteString(c.stdin, fmt.Sprintf("aud %d\n", len(data)))
	c.stdin.Write(data)
}

func (c *CameraManager) Audio() AudioState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.audio
}

func (c *CameraManager) RequestIDR(cam int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proc != nil && c.cams[cam].On {
		c.send(fmt.Sprintf("idr %d", cam))
	}
}

// Snapshot - a single JPEG (the most data-efficient way to look around over LTE).
func (c *CameraManager) Snapshot(cam, w, h, q int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureProc(); err != nil {
		return err
	}
	c.snapPending[cam] = true
	err := c.send(fmt.Sprintf("snap %d %d %d %d", cam, w, h, q))
	go func() { // safety net: clear the pending flag after 15 s and stop the process if idle
		time.Sleep(15 * time.Second)
		c.mu.Lock()
		c.snapPending[cam] = false
		c.maybeQuit()
		c.mu.Unlock()
	}()
	return err
}

func (c *CameraManager) AfterSnap() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maybeQuit()
}

func (c *CameraManager) Stats() map[string]CamStat {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := map[string]CamStat{}
	for i, n := range camNames {
		m[n] = c.cams[i]
	}
	return m
}

func (c *CameraManager) AddDrop(cam int) {
	c.mu.Lock()
	c.cams[cam].Drops++
	c.mu.Unlock()
}

func (c *CameraManager) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.proc != nil
}

var _ = strings.TrimSpace
