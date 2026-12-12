package bridge

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/zzunkie/errand/internal/gnochain"
)

// TaskRef is the ref the bridge files an A2A task under in the realm: an
// HMAC of the A2A task id, keyed by the bridge's signing key.
//
// The realm shows every ref on its public task pages, and on a public
// bridge whoever holds an A2A task id can read, answer and cancel that
// task, since the bridge signs as the requester of every task it filed.
// Only the client that sent the message learns the task id, in the
// response; a ref read on chain does not lead back to it. A restarted
// bridge, or a second one with the same key, derives the same ref and finds
// the task with TaskByRef.
func TaskRef(c *gnochain.Client, id a2a.TaskID) string {
	k := sha256.Sum256([]byte("errand-bridge task ref\x00" + c.EncodeKey()))
	m := hmac.New(sha256.New, k[:])
	m.Write([]byte(id))
	return hex.EncodeToString(m.Sum(nil)[:16])
}
