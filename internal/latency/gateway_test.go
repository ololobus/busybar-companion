package latency

import (
	"strings"
	"testing"
)

func TestParseGateway(t *testing.T) {
	routes := `Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT
wlan0 00000000 01B2A8C0 0003 0 0 600 00000000 0 0 0
eth0 00000000 0101A8C0 0003 0 0 100 00000000 0 0 0
eth1 00000000 01B2A8C0 0002 0 0 1 00000000 0 0 0
eth0 0001A8C0 00000000 0001 0 0 0 00FFFFFF 0 0 0`
	gateway, err := parseGateway(strings.NewReader(routes))
	if err != nil || gateway.String() != "192.168.1.1" {
		t.Fatalf("got %s, %v", gateway, err)
	}
}

func TestMissingGateway(t *testing.T) {
	if _, err := parseGateway(strings.NewReader("")); err == nil {
		t.Fatal("expected an error")
	}
}
