package latency

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// DefaultGateway reads Linux's main IPv4 routing table. Override it explicitly
// when policy routing, a VPN, or multiple networks make this ambiguous.
func DefaultGateway() (netip.Addr, error) {
	file, err := os.Open("/proc/net/route")
	if err != nil {
		return netip.Addr{}, err
	}
	defer file.Close()
	return parseGateway(file)
}

func parseGateway(r io.Reader) (netip.Addr, error) {
	var gateway netip.Addr
	var bestMetric uint64
	scanner := bufio.NewScanner(r)

	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 8 || fields[1] != "00000000" || fields[7] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(fields[3], 16, 32)
		if err != nil || flags&3 != 3 { // RTF_UP | RTF_GATEWAY
			continue
		}
		ip, err := strconv.ParseUint(fields[2], 16, 32)
		if err != nil || ip == 0 {
			continue
		}
		metric, err := strconv.ParseUint(fields[6], 10, 64)
		if err != nil || (gateway.IsValid() && metric >= bestMetric) {
			continue
		}

		var octets [4]byte
		binary.LittleEndian.PutUint32(octets[:], uint32(ip))
		gateway = netip.AddrFrom4(octets)
		bestMetric = metric
	}
	if err := scanner.Err(); err != nil {
		return netip.Addr{}, err
	}
	if !gateway.IsValid() {
		return netip.Addr{}, errors.New("no IPv4 default gateway found")
	}
	return gateway, nil
}
