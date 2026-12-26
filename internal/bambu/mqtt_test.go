package bambu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"net"
	"strings"
	"testing"
	"time"
)

func TestPacketEncoding(t *testing.T) {
	for _, size := range []int{0, 127, 128, 16383, 16384, maxPacket} {
		var buf bytes.Buffer
		body := bytes.Repeat([]byte{0x41}, size)
		if err := writePacket(&buf, 0x30, body); err != nil {
			t.Fatal(err)
		}
		p, err := readPacket(&buf)
		if err != nil || p.header != 0x30 || !bytes.Equal(body, p.body) {
			t.Fatalf("len=%d: %v", size, err)
		}
	}
	for _, bad := range [][]byte{{0x30, 0x80, 0x80, 0x80, 0x80}, {0x30, 0xff, 0xff, 0xff}, {0x30, 2, 1}} {
		if _, err := readPacket(bytes.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid packet", bad)
		}
	}
}

func TestSessionWithMockBroker(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, server := net.Pipe()
	defer server.Close()
	_ = server.SetDeadline(time.Now().Add(3 * time.Second))
	m := NewMonitor(true)
	cfg := Config{Serial: "TEST123", AccessCode: "secret"}
	result := make(chan error, 1)
	go func() { result <- m.session(ctx, client, cfg) }()
	read := func(header byte) []byte {
		t.Helper()
		p, err := readPacket(server)
		if err != nil || p.header != header {
			t.Fatalf("expected packet %02x, got %02x: %v", header, p.header, err)
		}
		return p.body
	}
	send := func(header byte, body []byte) {
		t.Helper()
		if err := writePacket(server, header, body); err != nil {
			t.Fatal(err)
		}
	}
	connect := read(0x10)
	if !bytes.HasPrefix(connect, []byte{0, 4, 'M', 'Q', 'T', 'T', 4, 0xc2, 0, keepAlive}) ||
		!bytes.HasSuffix(connect, append(mqttString("bblp"), mqttString("secret")...)) {
		t.Fatal("incorrect CONNECT")
	}
	send(0x20, []byte{0, 0})
	sub := read(0x82)
	if !bytes.Equal(sub, append(append([]byte{0, 1}, mqttString("device/TEST123/report")...), 0)) {
		t.Fatal("unexpected subscription")
	}
	send(0x90, []byte{0, 1, 0})
	req := read(0x30)
	if !bytes.Equal(req, append(mqttString("device/TEST123/request"), []byte(pushAll)...)) {
		t.Fatal("unexpected query")
	}
	send(0x30, append(mqttString("device/TEST123/report"), []byte(`{"print":{"command":"push_status","gcode_state":"RUNNING","mc_percent":12}}`)...))
	deadline := time.Now().Add(time.Second)
	for m.snapshot(time.Now()).State != "printing" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s := m.snapshot(time.Now()); s.State != "printing" || s.Progress == nil || *s.Progress != 12 {
		t.Fatal(s)
	}
	cancel()
	select {
	case <-result:
	case <-time.After(time.Second):
		t.Fatal("session did not stop")
	}
	if m.snapshot(time.Now()).State != "offline" {
		t.Fatal("disconnected session kept its telemetry")
	}
}

func TestCertificatePin(t *testing.T) {
	cert := []byte("example leaf certificate")
	sum := sha256.Sum256(cert)
	cfg := Config{IP: "192.168.1.23", Serial: "TEST123", AccessCode: "secret", CertSHA256: hex.EncodeToString(sum[:])}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	tc, err := cfg.tlsConfig()
	if err != nil {
		t.Fatal(err)
	}
	if err := tc.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Raw: cert}}}); err != nil {
		t.Fatal(err)
	}
	if err := tc.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Raw: []byte("different")}}}); err == nil {
		t.Fatal("accepted wrong certificate")
	}
	cfg.CertSHA256 = strings.Repeat("x", 64)
	if cfg.Validate() == nil {
		t.Fatal("accepted invalid fingerprint")
	}
}
