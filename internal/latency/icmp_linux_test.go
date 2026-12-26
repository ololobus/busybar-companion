package latency

import (
	"net/netip"
	"testing"
	"time"
)

func TestPingLoopback(t *testing.T) {
	if err := CheckPingPermission(); err != nil {
		t.Skipf("ICMP socket unavailable: %v", err)
	}
	rtt, err := Ping(netip.MustParseAddr("127.0.0.1"), time.Second)
	if err != nil || rtt <= 0 {
		t.Fatalf("loopback RTT: %s, %v", rtt, err)
	}
}
