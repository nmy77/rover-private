package main

import (
	"os"
	"syscall"
	"unsafe"
)

// openSerial opens a serial port in raw 8N1 mode (no x/sys dependency, plain syscall).
func openSerial(path string, baud int) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	var t syscall.Termios
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&t))); e != 0 {
		syscall.Close(fd)
		return nil, e
	}
	speed := uint32(syscall.B115200)
	switch baud {
	case 9600:
		speed = syscall.B9600
	case 57600:
		speed = syscall.B57600
	case 230400:
		speed = syscall.B230400
	case 460800:
		speed = syscall.B460800
	}
	t.Iflag = 0
	t.Oflag = 0
	t.Lflag = 0
	t.Cflag = speed | syscall.CS8 | syscall.CREAD | syscall.CLOCAL
	t.Ispeed = speed
	t.Ospeed = speed
	t.Cc[syscall.VMIN] = 0
	t.Cc[syscall.VTIME] = 1 // read timeout 100 ms
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(&t))); e != 0 {
		syscall.Close(fd)
		return nil, e
	}
	// flush
	syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(0x540B), 2) // TCFLSH
	return os.NewFile(uintptr(fd), path), nil
}
