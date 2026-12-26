package bambu

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"strings"
	"time"
)

const (
	maxPacket   = 1024 * 1024
	ioTimeout   = 10 * time.Second
	keepAlive   = 30 // MQTT seconds
	fullRefresh = 5 * time.Minute
	pushAll     = `{"pushing":{"sequence_id":"0","command":"pushall","version":1,"push_target":1}}`
)

// Config requires a leaf certificate fingerprint because Bambu's local MQTT
// certificates do not necessarily validate against the system trust store.
type Config struct {
	IP, Serial, AccessCode, CertSHA256 string
}

func (c Config) Enabled() bool {
	return c.IP != "" || c.Serial != "" || c.AccessCode != "" || c.CertSHA256 != ""
}

func (c Config) Validate() error {
	if !c.Enabled() {
		return nil
	}
	ip, err := netip.ParseAddr(c.IP)
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return errors.New("Bambu printer address must be a private IPv4 address")
	}
	if len(c.Serial) == 0 || len(c.Serial) > 64 || strings.IndexFunc(c.Serial, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	}) >= 0 {
		return errors.New("Bambu printer serial must be alphanumeric")
	}
	if len(c.AccessCode) == 0 || len(c.AccessCode) > 128 {
		return errors.New("set bambu-access-code in busy.conf (or BAMBU_ACCESS_CODE) to the printer's LAN access code")
	}
	if _, err := c.fingerprint(); err != nil {
		return err
	}
	return nil
}

func (c Config) fingerprint() ([]byte, error) {
	pin, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(c.CertSHA256), ":", ""))
	if err != nil || len(pin) != sha256.Size {
		return nil, errors.New("Bambu certificate SHA-256 fingerprint is required (64 hex digits)")
	}
	return pin, nil
}

func (c Config) tlsConfig() (*tls.Config, error) {
	pin, err := c.fingerprint()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// The explicitly configured leaf fingerprint replaces CA/hostname
		// validation, including for self-signed certificates.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("Bambu MQTT: missing peer certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(pin, sum[:]) != 1 {
				return errors.New("Bambu MQTT: certificate fingerprint mismatch")
			}
			return nil
		},
	}, nil
}

// Run keeps a read-only MQTT session. A failure never stops network monitoring.
func (m *Monitor) Run(ctx context.Context, config Config) {
	if !config.Enabled() {
		return
	}
	if err := config.Validate(); err != nil {
		log.Printf("Bambu monitoring disabled: %v", err)
		return
	}
	tlsConfig, err := config.tlsConfig()
	if err != nil {
		log.Printf("Bambu monitoring disabled: %v", err)
		return
	}
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: ioTimeout}, Config: tlsConfig}
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(config.IP, "8883"))
		started := time.Now()
		if err == nil {
			err = m.session(ctx, conn, config)
			conn.Close()
		}
		m.setConnected(false)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) >= time.Minute {
			backoff = 5 * time.Second
		}
		log.Printf("Bambu MQTT disconnected: %v; retrying in %s", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

// Small MQTT 3.1.1 subset: clean session, one QoS 0 report subscription,
// QoS 0 full-status query and keepalive. No arbitrary command publisher.
type packet struct {
	header byte
	body   []byte
}

func mqttString(s string) []byte {
	return append([]byte{byte(len(s) >> 8), byte(len(s))}, []byte(s)...)
}

func writePacket(w io.Writer, header byte, body []byte) error {
	if len(body) > maxPacket {
		return errors.New("MQTT packet too large")
	}
	data := []byte{header}
	for n := len(body); ; {
		b := byte(n % 128)
		n /= 128
		if n > 0 {
			b |= 128
		}
		data = append(data, b)
		if n == 0 {
			break
		}
	}
	data = append(data, body...)
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return err
}

func readPacket(r io.Reader) (packet, error) {
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return packet{}, err
	}
	p := packet{header: b[0]}
	n := 0
	for i := 0; i < 4; i++ {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return packet{}, err
		}
		n += int(b[0]&127) << (7 * i)
		if n > maxPacket {
			return packet{}, errors.New("MQTT packet too large")
		}
		if b[0]&128 == 0 {
			p.body = make([]byte, n)
			_, err := io.ReadFull(r, p.body)
			return p, err
		}
	}
	return packet{}, errors.New("invalid MQTT remaining length")
}

func send(conn net.Conn, header byte, body []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(ioTimeout)); err != nil {
		return err
	}
	return writePacket(conn, header, body)
}

func (m *Monitor) session(ctx context.Context, conn net.Conn, c Config) error {
	defer conn.Close()
	// Closing on cancellation also interrupts a blocked handshake/read.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	body := append(mqttString("MQTT"), 4, 0xc2, 0, keepAlive)
	body = append(body, mqttString("busybar"+hex.EncodeToString(random[:]))...)
	body = append(body, mqttString("bblp")...)
	body = append(body, mqttString(c.AccessCode)...)
	if err := send(conn, 0x10, body); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(ioTimeout))
	p, err := readPacket(conn)
	if err != nil {
		return err
	}
	if p.header != 0x20 || len(p.body) != 2 || p.body[0] != 0 || p.body[1] != 0 {
		return errors.New("MQTT connection rejected (check LAN access code)")
	}

	reportTopic := "device/" + c.Serial + "/report"
	requestTopic := "device/" + c.Serial + "/request"
	sub := append([]byte{0, 1}, mqttString(reportTopic)...)
	sub = append(sub, 0) // QoS 0
	if err := send(conn, 0x82, sub); err != nil {
		return err
	}
	// A broker may send PUBLISH before SUBACK. Accept these reports too.
	_ = conn.SetReadDeadline(time.Now().Add(ioTimeout))
	m.setConnected(true)
	defer m.setConnected(false)
	for {
		p, err = readPacket(conn)
		if err != nil {
			return err
		}
		if p.header == 0x90 {
			if len(p.body) != 3 || p.body[0] != 0 || p.body[1] != 1 || p.body[2] != 0 {
				return errors.New("MQTT report subscription rejected")
			}
			break
		}
		if err := m.handlePublish(p, reportTopic); err != nil {
			return err
		}
	}
	_ = conn.SetReadDeadline(time.Time{})
	query := func() error {
		return send(conn, 0x30, append(mqttString(requestTopic), []byte(pushAll)...))
	}
	if err := query(); err != nil {
		return err
	}

	type received struct {
		packet packet
		err    error
	}
	incoming := make(chan received)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			p, err := readPacket(conn)
			select {
			case incoming <- received{p, err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	lastQuery := time.Now()
	pingPending := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg := <-incoming:
			if msg.err != nil {
				return msg.err
			}
			if msg.packet.header == 0xd0 && len(msg.packet.body) == 0 {
				pingPending = false
			} else if err := m.handlePublish(msg.packet, reportTopic); err != nil {
				return err
			}
		case <-ticker.C:
			if pingPending {
				return errors.New("MQTT keepalive unanswered")
			}
			if err := send(conn, 0xc0, nil); err != nil {
				return err
			}
			pingPending = true
			if time.Since(lastQuery) >= fullRefresh {
				if err := query(); err != nil {
					return err
				}
				lastQuery = time.Now()
			}
		}
	}
}

func (m *Monitor) handlePublish(p packet, topic string) error {
	if p.header&0xf0 != 0x30 || p.header&0x06 != 0 || len(p.body) < 2 {
		return fmt.Errorf("unexpected MQTT packet 0x%02x", p.header)
	}
	n := int(p.body[0])<<8 | int(p.body[1])
	if n == 0 || n > len(p.body)-2 {
		return errors.New("invalid MQTT publish topic")
	}
	if string(p.body[2:2+n]) == topic && p.header&1 == 0 {
		// Do not treat retained, potentially stale reports as live telemetry.
		m.accept(p.body[2+n:], time.Now())
	}
	return nil
}
