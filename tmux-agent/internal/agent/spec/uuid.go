package spec

import (
	"crypto/rand"
	"fmt"
	"regexp"
)

// NewUUID is a random (version 4) UUID.
func NewUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails on Linux
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// uuidRe is the shape a session id must have before it goes into a
// command another program types into a shell.
var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// CanResume reports whether agent a can resume session, by an id with the
// shape of a UUID.
func CanResume(a Agent, session string) bool {
	_, ok := a.(Resumer)
	return ok && uuidRe.MatchString(session)
}
