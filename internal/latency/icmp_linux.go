package latency

import (
	"bytes"
	"crypto/rand"
	"net"
	"net/netip"
	"os"
	"syscall"
	"time"
)

// Linux datagram ICMP sockets let us ping without invoking an external command
// or granting CAP_NET_RAW. The kernel supplies the checksum and identifier.
func pingSocket() (net.PacketConn, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, syscall.IPPROTO_ICMP)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "icmp")
	defer file.Close()

	if err := syscall.Bind(fd, &syscall.SockaddrInet4{}); err != nil {
		return nil, err
	}
	return net.FilePacketConn(file)
}

func CheckPingPermission() error {
	conn, err := pingSocket()
	if err != nil {
		return err
	}
	return conn.Close()
}

func Ping(target netip.Addr, timeout time.Duration) (time.Duration, error) {
	conn, err := pingSocket()
	if err != nil {
		return 0, err
	}
	defer conn.Close()

	request := make([]byte, 24)
	request[0] = 8 // ICMP Echo Request
	request[7] = 1 // Sequence number
	if _, err := rand.Read(request[8:]); err != nil {
		return 0, err
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return 0, err
	}

	start := time.Now()
	if _, err := conn.WriteTo(request, &net.UDPAddr{IP: target.AsSlice()}); err != nil {
		return 0, err
	}

	var reply [256]byte
	for {
		n, from, err := conn.ReadFrom(reply[:])
		rtt := time.Since(start)
		if err != nil {
			return 0, err
		}
		addr, ok := from.(*net.UDPAddr)
		if ok && addr.IP.Equal(net.IP(target.AsSlice())) &&
			n == len(request) && reply[0] == 0 && reply[1] == 0 &&
			bytes.Equal(reply[6:n], request[6:]) {
			return rtt, nil
		}
	}
}
