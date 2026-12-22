//go:build integration

package sqlstoretest

import (
	"bytes"
	"net"
	"sync"
)

// Interruption is a driver connection that runs Before once, ahead of the first
// packet that carries Statement, so another writer acts between two statements
// of one operation.
type Interruption struct {
	net.Conn
	Statement string
	Before    func() error

	once    sync.Once
	failure error
}

func (i *Interruption) Write(data []byte) (int, error) {
	if bytes.Contains(data, []byte(i.Statement)) {
		i.once.Do(func() { i.failure = i.Before() })
		if i.failure != nil {
			return 0, i.failure
		}
	}
	return i.Conn.Write(data)
}
