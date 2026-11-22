package visitweb

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"time"

	"newmill-platform/internal/modules/videovisits"
)

// SessionTTL is how long a joined browser keeps its place in a visit. The
// visit ending closes it sooner.
const SessionTTL = 3 * time.Hour

// maxSessions bounds the sessions held in memory.
const maxSessions = 10000

type session struct {
	tenantID, visitID string
	role              videovisits.Role
	expires           time.Time
}

// sessions maps the hash of a browser's session cookie to its visit. Only the
// hash is held; the cookie value is never stored or logged.
type sessions struct {
	mu sync.Mutex
	m  map[[32]byte]session
}

func newSessions() *sessions { return &sessions{m: map[[32]byte]session{}} }

// add creates a session and returns the cookie value, or "" when full.
func (s *sessions) add(sess session, now time.Time) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	v := base64.RawURLEncoding.EncodeToString(b[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.m) >= maxSessions {
		for k, o := range s.m {
			if !now.Before(o.expires) {
				delete(s.m, k)
			}
		}
		if len(s.m) >= maxSessions {
			return "", nil
		}
	}
	s.m[sha256.Sum256([]byte(v))] = sess
	return v, nil
}

// get returns the live session for a cookie value.
func (s *sessions) get(v string, now time.Time) (session, bool) {
	if len(v) != 43 {
		return session{}, false
	}
	k := sha256.Sum256([]byte(v))
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.m[k]
	if !ok {
		return session{}, false
	}
	if !now.Before(sess.expires) {
		delete(s.m, k)
		return session{}, false
	}
	return sess, true
}
