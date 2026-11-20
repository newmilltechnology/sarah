// Package turnrelay runs the video visits' relay: a TURN server (RFC 8656)
// inside our own server, for when the clinician's computer and the client's
// browser cannot reach each other directly. It is built on pion/turn
// (approved by Nicky, 2026-11-20). Video passes through it encrypted end to
// end (WebRTC's DTLS-SRTP); the relay cannot read it.
//
// What it guards against:
//   - Anyone using it: every credential is for one visit and one side,
//     made from a secret that lives only in memory, new at every start,
//     and expires (CredentialTTL).
//   - Reaching the clinic's own network through it: it refuses to relay to
//     loopback, private, link-local, multicast or unspecified addresses,
//     and to its own public address.
//   - Being used up: a few allocations per credential, a cap per source
//     address, and a cap overall.
//   - Leaking: it logs nothing, and nothing is stored.
package turnrelay

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/logging"
	"github.com/pion/turn/v4"
)

// Realm names the relay in the TURN exchange.
const Realm = "bedstone"

const (
	// CredentialTTL is how long a credential works; it matches the client's
	// visit session.
	CredentialTTL = 3 * time.Hour
	// PerCredential is how many relays one credential may hold at once: a
	// browser asks for one, and a reload may briefly hold a second.
	PerCredential = 3
	// PerSource caps relays held from one source IP address, so one
	// network cannot take them all.
	PerSource = 12
	// MaxAllocations caps relays in use across the server.
	MaxAllocations = 200
)

var (
	// ErrConfig means the relay was not given a usable listen address,
	// public address and port range.
	ErrConfig = errors.New("turnrelay: listen address, public IP and relay port range are all required")
	// ErrStart means the relay could not start; the cause is not shown.
	ErrStart = errors.New("turnrelay: could not start")
)

// Config is where the relay listens and what browsers are told. None of it
// has a default: the server runs the relay only when all of it is set
// (NEWMILL_TURN_LISTEN, NEWMILL_TURN_PUBLIC_IP, NEWMILL_TURN_PORTS).
type Config struct {
	// Listen is the UDP host:port to listen on.
	Listen string
	// PublicIP is the address browsers reach the relay at.
	PublicIP net.IP
	// PortMin and PortMax bound the UDP ports relays are opened on.
	PortMin, PortMax uint16
}

// Validate reports ErrConfig unless every value is set and usable. The
// error never repeats a value.
func (c Config) Validate() error {
	if c.Listen == "" || c.PublicIP == nil || c.PublicIP.IsUnspecified() || c.PortMin == 0 || c.PortMax < c.PortMin {
		return ErrConfig
	}
	if _, port, err := net.SplitHostPort(c.Listen); err != nil || port == "" || port == "0" {
		return ErrConfig
	} else if p, err := strconv.ParseUint(port, 10, 16); err != nil || p == 0 {
		return ErrConfig
	}
	return nil
}

// ParsePorts reads a port range written "lo-hi", such as the value of
// NEWMILL_TURN_PORTS. The error never repeats the value.
func ParsePorts(s string) (lo, hi uint16, err error) {
	a, b, ok := strings.Cut(strings.TrimSpace(s), "-")
	if !ok {
		return 0, 0, ErrConfig
	}
	l, err1 := strconv.ParseUint(a, 10, 16)
	h, err2 := strconv.ParseUint(b, 10, 16)
	if err1 != nil || err2 != nil || l == 0 || h < l {
		return 0, 0, ErrConfig
	}
	return uint16(l), uint16(h), nil
}

// Relay is a running TURN server. It is safe for concurrent use.
type Relay struct {
	server  *turn.Server
	secret  []byte
	urls    []string
	clock   func() time.Time
	mu      sync.Mutex
	inUse   map[string]int // allocations by username
	bySrc   map[string]int // allocations by source IP
	total   int
	allowed func(net.IP) bool
	once    sync.Once
}

// Start starts the relay. It stops when ctx ends or Close is called.
func Start(ctx context.Context, cfg Config) (*Relay, error) {
	return start(ctx, cfg, time.Now)
}

func start(ctx context.Context, cfg Config, clock func() time.Time) (*Relay, error) {
	if ctx == nil || clock == nil {
		return nil, ErrConfig
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	_, port, _ := net.SplitHostPort(cfg.Listen)
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, ErrStart
	}
	own := append(net.IP(nil), cfg.PublicIP...)
	r := &Relay{secret: secret, clock: clock, inUse: map[string]int{}, bySrc: map[string]int{}}
	r.allowed = func(ip net.IP) bool { return PublicPeer(ip) && !ip.Equal(own) }
	host := cfg.PublicIP.String()
	if cfg.PublicIP.To4() == nil {
		host = "[" + host + "]"
	}
	r.urls = []string{"stun:" + host + ":" + port, "turn:" + host + ":" + port + "?transport=udp"}

	conn, err := net.ListenPacket("udp", cfg.Listen)
	if err != nil {
		return nil, ErrStart
	}
	bind, _, _ := net.SplitHostPort(cfg.Listen)
	r.server, err = turn.NewServer(turn.ServerConfig{
		Realm:         Realm,
		LoggerFactory: quiet{},
		AuthHandler:   r.auth,
		QuotaHandler:  r.quota,
		EventHandler: turn.EventHandler{
			OnAllocationCreated: func(src, _ net.Addr, _, username, _ string, _ net.Addr, _ int) { r.created(username, src) },
			OnAllocationDeleted: func(src, _ net.Addr, _, username, _ string) { r.deleted(username, src) },
		},
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn: conn,
			RelayAddressGenerator: &turn.RelayAddressGeneratorPortRange{
				RelayAddress: cfg.PublicIP,
				Address:      bind,
				MinPort:      cfg.PortMin,
				MaxPort:      cfg.PortMax,
			},
			PermissionHandler: func(_ net.Addr, peer net.IP) bool { return r.allowed(peer) },
		}},
	})
	if err != nil {
		_ = conn.Close()
		return nil, ErrStart
	}
	go func() {
		<-ctx.Done()
		_ = r.Close()
	}()
	return r, nil
}

// Close stops the relay and ends every relay in use. It may be called more
// than once.
func (r *Relay) Close() error {
	var err error
	r.once.Do(func() { err = r.server.Close() })
	return err
}

// Credential is one side's way into the relay for one visit.
type Credential struct {
	URLs       []string
	Username   string
	Credential string
}

// For makes a credential for one side of one visit. The username carries
// only its expiry and an opaque tag, never a name.
func (r *Relay) For(visitID, role string) Credential {
	expires := r.clock().Add(CredentialTTL).Unix()
	tag := r.mac([]byte("tag|" + visitID + "|" + role))[:12]
	user := strconv.FormatInt(expires, 10) + ":" + base64.RawURLEncoding.EncodeToString(tag)
	return Credential{URLs: append([]string(nil), r.urls...), Username: user,
		Credential: base64.StdEncoding.EncodeToString(r.mac([]byte("pw|" + user)))}
}

func (r *Relay) mac(b []byte) []byte {
	m := hmac.New(sha256.New, r.secret)
	_, _ = m.Write(b)
	return m.Sum(nil)
}

// auth answers the server's question for a username: the key, if the
// username is one we made and has not expired.
func (r *Relay) auth(username, realm string, _ net.Addr) ([]byte, bool) {
	exp, _, ok := strings.Cut(username, ":")
	if !ok || realm != Realm {
		return nil, false
	}
	t, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || r.clock().Unix() >= t {
		return nil, false
	}
	pw := base64.StdEncoding.EncodeToString(r.mac([]byte("pw|" + username)))
	return turn.GenerateAuthKey(username, realm, pw), true
}

func (r *Relay) quota(username, _ string, src net.Addr) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inUse[username] < PerCredential && r.bySrc[srcIP(src)] < PerSource && r.total < MaxAllocations
}

func (r *Relay) created(username string, src net.Addr) {
	r.mu.Lock()
	r.inUse[username]++
	r.bySrc[srcIP(src)]++
	r.total++
	r.mu.Unlock()
}

func (r *Relay) deleted(username string, src net.Addr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inUse[username] == 0 {
		return
	}
	ip := srcIP(src)
	r.inUse[username]--
	r.bySrc[ip]--
	r.total--
	if r.inUse[username] == 0 {
		delete(r.inUse, username)
	}
	if r.bySrc[ip] <= 0 {
		delete(r.bySrc, ip)
	}
}

// srcIP is the source's IP address without its port.
func srcIP(a net.Addr) string {
	if a == nil {
		return ""
	}
	if u, ok := a.(*net.UDPAddr); ok {
		return u.IP.String()
	}
	host, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return host
}

// PublicPeer reports whether the relay may send to ip: only to addresses
// on the public internet.
func PublicPeer(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 0, // "this network"
			v4[0] == 100 && v4[1]&0xc0 == 64,         // carrier-grade NAT, 100.64.0.0/10
			v4[0] == 192 && v4[1] == 0 && v4[2] == 0, // IETF protocol assignments
			v4[0] >= 240:                             // reserved and broadcast
			return false
		}
	}
	return true
}

// quiet is a logger factory whose loggers write nothing: the relay sees
// addresses and usernames, and none of it is to be logged.
type quiet struct{}

func (quiet) NewLogger(string) logging.LeveledLogger { return quietLogger{} }

type quietLogger struct{}

func (quietLogger) Trace(string)          {}
func (quietLogger) Tracef(string, ...any) {}
func (quietLogger) Debug(string)          {}
func (quietLogger) Debugf(string, ...any) {}
func (quietLogger) Info(string)           {}
func (quietLogger) Infof(string, ...any)  {}
func (quietLogger) Warn(string)           {}
func (quietLogger) Warnf(string, ...any)  {}
func (quietLogger) Error(string)          {}
func (quietLogger) Errorf(string, ...any) {}
