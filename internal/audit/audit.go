// Package audit is the core audit chain for newmill-platform. It defines the
// audit Event, a canonical byte encoding and a SHA-256 hash that link events
// into one chain per tenant, a Store interface with an in-memory
// implementation for tests, a Writer that appends to the chain, and Verify,
// which walks a chain and finds the first broken link.
//
// Events hold record ids only, never names or content. A TenantID, ActorUserID
// or ObjectID points at a record somewhere else; the audit chain itself never
// carries a person's name, contact detail, or any clinical or operational
// content. That is what keeps the chain safe to store and hash as-is.
package audit

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"time"
)

// GenesisPrevHash is the PrevHash of the first event in a chain: 64 zeros,
// the hex string of 32 zero bytes. No real event hashes to it.
const GenesisPrevHash = "0000000000000000000000000000000000000000000000000000000000000000"

// Event is one entry in a tenant's audit chain. Every field is an id, a
// coarse label, or a timestamp: never a name and never content. See the
// package comment.
type Event struct {
	TenantID    string
	ActorUserID string
	Action      string
	ObjectType  string
	ObjectID    string
	Outcome     string
	Source      string
	At          time.Time
	PrevHash    string
	Hash        string
}

// Canonical encodes every field of e except Hash into bytes: each field in a
// fixed order, each preceded by its byte length as a 64-bit big-endian
// integer. At is encoded as UTC RFC 3339 with nanoseconds.
//
// The length prefixes make the encoding injective: two different events never
// encode to the same bytes, because a field's bytes can only be read back one
// way. Callers must treat the result as read-only.
func Canonical(e Event) []byte {
	buf := make([]byte, 0, 9*8+len(e.TenantID)+len(e.ActorUserID)+len(e.Action)+
		len(e.ObjectType)+len(e.ObjectID)+len(e.Outcome)+len(e.Source)+len(e.PrevHash))
	buf = appendField(buf, e.TenantID)
	buf = appendField(buf, e.ActorUserID)
	buf = appendField(buf, e.Action)
	buf = appendField(buf, e.ObjectType)
	buf = appendField(buf, e.ObjectID)
	buf = appendField(buf, e.Outcome)
	buf = appendField(buf, e.Source)
	buf = appendField(buf, e.At.UTC().Format(time.RFC3339Nano))
	buf = appendField(buf, e.PrevHash)
	return buf
}

// appendField appends s to buf behind a 64-bit big-endian length prefix.
func appendField(buf []byte, s string) []byte {
	var prefix [8]byte
	binary.BigEndian.PutUint64(prefix[:], uint64(len(s)))
	buf = append(buf, prefix[:]...)
	return append(buf, s...)
}

// ComputeHash returns the hex SHA-256 of e.PrevHash's bytes followed by
// Canonical(e). The Hash field of e itself is ignored, so a hash can always
// be recomputed from a stored event and compared against the stored Hash.
func ComputeHash(e Event) string {
	h := sha256.New()
	h.Write([]byte(e.PrevHash))
	h.Write(Canonical(e))
	return hex.EncodeToString(h.Sum(nil))
}

// Verify walks a chain and reports whether every event links to the one
// before it. The first event must have PrevHash GenesisPrevHash; every later
// event must have the Hash of the event before it; and every event's Hash
// must equal ComputeHash of itself. When the chain holds, Verify returns
// true and -1. When it does not, it returns false and the index of the first
// event whose PrevHash or Hash does not match.
func Verify(events []Event) (ok bool, firstBad int) {
	wantPrev := GenesisPrevHash
	for i := range events {
		e := events[i]
		if e.PrevHash != wantPrev || e.Hash != ComputeHash(e) {
			return false, i
		}
		wantPrev = e.Hash
	}
	return true, -1
}
