package core

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"sync/atomic"
)

// IDSource makes the ids of decision records (ADR-040): a prefix drawn at
// start and a counter, so an id is unique to one source and cheap to make
// on the decision path.
type IDSource struct {
	prefix string
	n      atomic.Uint64
}

// NewIDSource returns a source with a fresh random prefix.
func NewIDSource() *IDSource {
	var seed [8]byte
	rand.Read(seed[:])
	return &IDSource{prefix: hex.EncodeToString(seed[:]) + "-"}
}

// Next returns a new id.
func (s *IDSource) Next() string { return s.prefix + strconv.FormatUint(s.n.Add(1), 10) }
