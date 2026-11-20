package turnrelay

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/turn/v4"
)

const visitID = "7777aaaa-7777-4777-8777-77777777abcd"

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// run runs a relay on loopback. Loopback peers are refused in real use,
// so the test lets them through.
func run(t *testing.T) (*Relay, *clock, string) {
	t.Helper()
	l, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.LocalAddr().String()
	_ = l.Close()
	c := &clock{now: time.Now()}
	r, err := start(context.Background(), Config{Listen: addr, PublicIP: net.ParseIP("127.0.0.1"), PortMin: 41000, PortMax: 41999}, c.Now)
	if err != nil {
		t.Fatal(err)
	}
	r.allowed = func(net.IP) bool { return true }
	t.Cleanup(func() { _ = r.Close() })
	return r, c, addr
}

func client(t *testing.T, server string, cred Credential) (*turn.Client, net.PacketConn) {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c, err := turn.NewClient(&turn.ClientConfig{STUNServerAddr: server, TURNServerAddr: server, Conn: conn,
		Username: cred.Username, Password: cred.Credential, Realm: Realm, LoggerFactory: quiet{}, RTO: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(); _ = conn.Close() })
	return c, conn
}

func TestStartNeedsEveryValue(t *testing.T) {
	ip := net.ParseIP("203.0.113.7")
	for _, c := range []Config{
		{},
		{Listen: "127.0.0.1:3478", PortMin: 40000, PortMax: 40100},
		{Listen: "127.0.0.1:3478", PublicIP: net.IPv4zero, PortMin: 40000, PortMax: 40100},
		{Listen: "127.0.0.1:3478", PublicIP: ip},
		{Listen: "127.0.0.1:3478", PublicIP: ip, PortMin: 40100, PortMax: 40000},
		{Listen: "127.0.0.1", PublicIP: ip, PortMin: 40000, PortMax: 40100},
		{Listen: "127.0.0.1:0", PublicIP: ip, PortMin: 40000, PortMax: 40100},
		{Listen: "127.0.0.1:99999", PublicIP: ip, PortMin: 40000, PortMax: 40100},
	} {
		if err := c.Validate(); !errors.Is(err, ErrConfig) {
			t.Fatalf("%+v: %v", c, err)
		}
		if _, err := Start(context.Background(), c); !errors.Is(err, ErrConfig) {
			t.Fatalf("start %+v: %v", c, err)
		}
	}
	if err := (Config{Listen: "0.0.0.0:3478", PublicIP: ip, PortMin: 40000, PortMax: 40100}).Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := start(context.Background(), Config{Listen: "127.0.0.1:3478", PublicIP: ip, PortMin: 1, PortMax: 2}, nil); !errors.Is(err, ErrConfig) {
		t.Fatal("nil clock accepted")
	}
}

func TestParsePorts(t *testing.T) {
	if lo, hi, err := ParsePorts(" 49160-49200 "); err != nil || lo != 49160 || hi != 49200 {
		t.Fatalf("%d %d %v", lo, hi, err)
	}
	for _, bad := range []string{"", "49160", "49200-49160", "0-10", "a-b", "1-70000", "SYNTH-secret"} {
		_, _, err := ParsePorts(bad)
		if !errors.Is(err, ErrConfig) || strings.Contains(err.Error(), bad) && bad != "" {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestStopsWithItsContext(t *testing.T) {
	l, _ := net.ListenPacket("udp", "127.0.0.1:0")
	addr := l.LocalAddr().String()
	_ = l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	r, err := Start(ctx, Config{Listen: addr, PublicIP: net.ParseIP("127.0.0.1"), PortMin: 42000, PortMax: 42099})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	deadline := time.Now().Add(3 * time.Second)
	for {
		// Once the relay has stopped, its port can be taken again.
		if c, err := net.ListenPacket("udp", addr); err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the relay did not stop with its context")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("a second close: %v", err)
	}
}

func TestCredentials(t *testing.T) {
	r, c, addr := run(t)
	a := r.For(visitID, "client")
	b := r.For(visitID, "clinician")
	if a.Username == b.Username || a.Credential == b.Credential {
		t.Fatal("both sides got the same credential")
	}
	if strings.Contains(a.Username, visitID) || strings.Contains(a.Username, "client") {
		t.Fatalf("the username names the visit: %q", a.Username)
	}
	_, port, _ := net.SplitHostPort(addr)
	if len(a.URLs) != 2 || a.URLs[0] != "stun:127.0.0.1:"+port || a.URLs[1] != "turn:127.0.0.1:"+port+"?transport=udp" {
		t.Fatalf("urls %q", a.URLs)
	}
	if _, ok := r.auth(a.Username, Realm, nil); !ok {
		t.Fatal("a fresh credential was refused")
	}
	if _, ok := r.auth(a.Username, "other", nil); ok {
		t.Fatal("another realm was accepted")
	}
	if _, ok := r.auth("nope", Realm, nil); ok {
		t.Fatal("a made-up username was accepted")
	}
	c.add(CredentialTTL)
	if _, ok := r.auth(a.Username, Realm, nil); ok {
		t.Fatal("an expired credential was accepted")
	}
	// Another start has another secret: old credentials stop working.
	r2, _, _ := run(t)
	if bytes.Equal(r2.auth2(a.Username), r.auth2(a.Username)) {
		t.Fatal("two starts share a secret")
	}
}

// auth2 is the key for a username without the expiry check.
func (r *Relay) auth2(username string) []byte {
	return r.mac([]byte("pw|" + username))
}

func TestRelaysForAGoodCredentialOnly(t *testing.T) {
	r, _, addr := run(t)
	peer, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	good, _ := client(t, addr, r.For(visitID, "client"))
	relay, err := good.Allocate()
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	defer relay.Close()
	if _, err := relay.WriteTo([]byte("SYNTH frame"), peer.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	_ = peer.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, from, err := peer.ReadFrom(buf)
	if err != nil || string(buf[:n]) != "SYNTH frame" {
		t.Fatalf("peer got %q, %v", buf[:n], err)
	}
	if !strings.HasPrefix(from.String(), "127.0.0.1:41") {
		t.Fatalf("relayed from %s, outside the port range", from)
	}

	bad := r.For(visitID, "client")
	bad.Credential = "SYNTH-wrong"
	wrong, _ := client(t, addr, bad)
	if _, err := wrong.Allocate(); err == nil {
		t.Fatal("a wrong password got a relay")
	}
}

func TestQuotaPerCredential(t *testing.T) {
	r, _, addr := run(t)
	cred := r.For(visitID, "client")
	for i := 0; i < PerCredential; i++ {
		c, _ := client(t, addr, cred)
		if _, err := c.Allocate(); err != nil {
			t.Fatalf("allocation %d: %v", i+1, err)
		}
	}
	c, _ := client(t, addr, cred)
	if _, err := c.Allocate(); err == nil {
		t.Fatal("one credential held more relays than allowed")
	}
}

func TestQuotaPerSource(t *testing.T) {
	r, _, addr := run(t)
	// Every client here comes from 127.0.0.1, each on its own credential.
	for i := 0; i < PerSource; i++ {
		c, _ := client(t, addr, r.For(visitID, "client-"+string(rune('a'+i))))
		if _, err := c.Allocate(); err != nil {
			t.Fatalf("allocation %d: %v", i+1, err)
		}
	}
	c, _ := client(t, addr, r.For(visitID, "one-more"))
	if _, err := c.Allocate(); err == nil {
		t.Fatal("one source address held more relays than allowed")
	}
}

func TestRefusesItsOwnPublicAddress(t *testing.T) {
	l, _ := net.ListenPacket("udp", "127.0.0.1:0")
	addr := l.LocalAddr().String()
	_ = l.Close()
	r, err := Start(context.Background(), Config{Listen: addr, PublicIP: net.ParseIP("203.0.113.7"), PortMin: 43000, PortMax: 43099})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.allowed(net.ParseIP("203.0.113.7")) || !r.allowed(net.ParseIP("203.0.113.8")) || r.allowed(net.ParseIP("10.0.0.1")) {
		t.Fatal("the peer check is wrong")
	}
}

func TestPublicPeerOnly(t *testing.T) {
	for ip, want := range map[string]bool{
		"203.0.113.7": true, "8.8.8.8": true, "2001:4860:4860::8888": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.10": false,
		"169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false, "0.1.2.3": false,
		"224.0.0.1": false, "255.255.255.255": false, "240.0.0.1": false, "192.0.0.8": false,
		"::1": false, "fe80::1": false, "fc00::1": false, "::": false, "ff02::1": false,
		"::ffff:10.0.0.1": false,
	} {
		if got := PublicPeer(net.ParseIP(ip)); got != want {
			t.Fatalf("%s: %v, want %v", ip, got, want)
		}
	}
	if PublicPeer(nil) {
		t.Fatal("nil allowed")
	}
}

func TestRelayRefusesPrivatePeersByDefault(t *testing.T) {
	r, _, addr := run(t)
	r.allowed = func(ip net.IP) bool { return PublicPeer(ip) }
	peer, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	c, _ := client(t, addr, r.For(visitID, "client"))
	relay, err := c.Allocate()
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	_, _ = relay.WriteTo([]byte("SYNTH"), peer.LocalAddr())
	_ = peer.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
	if _, _, err := peer.ReadFrom(make([]byte, 16)); err == nil {
		t.Fatal("the relay reached a loopback address")
	}
}
