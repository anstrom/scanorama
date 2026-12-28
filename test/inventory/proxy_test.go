//go:build integration || inventorybench

package inventory

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// statement is one statement the server sent to PostgreSQL.
type statement struct {
	SQL  string
	Args []any // text parameters, nil for NULL
	Rows int
	// Took is from the first message of the statement to PostgreSQL being
	// ready again, so it includes reading the rows.
	Took time.Duration
}

// proxy passes a PostgreSQL connection through and records its statements. It
// sits between any driver and server, so counting needs no production hook.
type proxy struct {
	listener net.Listener
	target   string

	mu         sync.Mutex
	recording  bool
	statements []statement
}

func newProxy(t *testing.T, target string) *proxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &proxy{listener: listener, target: target}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go p.serve(client)
		}
	}()
	return p
}

func (p *proxy) port() int { return p.listener.Addr().(*net.TCPAddr).Port }

// record returns the statements sent while run was running.
func (p *proxy) record(run func()) []statement {
	p.mu.Lock()
	p.recording, p.statements = true, nil
	p.mu.Unlock()
	run()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recording = false
	return p.statements
}

// session is what one connection is in the middle of. lib/pq waits for each
// statement to finish before it sends the next.
type session struct {
	mu      sync.Mutex
	current statement
	started time.Time
	execute bool
}

func (p *proxy) serve(client net.Conn) {
	defer func() { _ = client.Close() }()
	server, err := net.Dial("tcp", p.target)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()

	// The startup message has no type byte. Tests connect without TLS.
	reader := bufio.NewReader(client)
	var length [4]byte
	if _, err := io.ReadFull(reader, length[:]); err != nil {
		return
	}
	startup := make([]byte, binary.BigEndian.Uint32(length[:])-4)
	if _, err := io.ReadFull(reader, startup); err != nil {
		return
	}
	if _, err := server.Write(append(length[:], startup...)); err != nil {
		return
	}
	s := &session{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		forward(bufio.NewReader(server), client, func(kind byte, body []byte) { p.fromServer(s, kind) })
		_ = client.Close()
	}()
	forward(reader, server, func(kind byte, body []byte) { s.fromClient(kind, body) })
	_ = server.Close()
	<-done
}

// forward copies messages, showing each to see before it is sent on.
func forward(from *bufio.Reader, to io.Writer, see func(byte, []byte)) {
	for {
		var header [5]byte
		if _, err := io.ReadFull(from, header[:]); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(header[1:])-4)
		if _, err := io.ReadFull(from, body); err != nil {
			return
		}
		see(header[0], body)
		if _, err := to.Write(append(header[:], body...)); err != nil {
			return
		}
	}
}

func (s *session) fromClient(kind byte, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if (kind == 'Q' || kind == 'P') && s.started.IsZero() {
		s.started = time.Now()
	}
	buf := bytes.NewBuffer(body)
	switch kind {
	case 'Q':
		s.current.SQL, s.execute = cString(buf), true
	case 'P':
		cString(buf) // statement name
		s.current.SQL = cString(buf)
	case 'B':
		s.current.Args = bindArgs(buf)
	case 'E':
		s.execute = true
	}
}

func (p *proxy) fromServer(s *session, kind byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch kind {
	case 'D':
		s.current.Rows++
	case 'Z': // ready for the next statement
		if !s.execute {
			return
		}
		s.current.Took = time.Since(s.started)
		p.mu.Lock()
		if p.recording {
			p.statements = append(p.statements, s.current)
		}
		p.mu.Unlock()
		s.current, s.started, s.execute = statement{}, time.Time{}, false
	}
}

func cString(buf *bytes.Buffer) string {
	s, err := buf.ReadString(0)
	if err != nil {
		return s
	}
	return s[:len(s)-1]
}

// bindArgs reads the parameters of a Bind message, which lib/pq sends as text.
func bindArgs(buf *bytes.Buffer) []any {
	cString(buf) // portal
	cString(buf) // statement
	formats := int(binary.BigEndian.Uint16(buf.Next(2)))
	buf.Next(2 * formats)
	args := make([]any, binary.BigEndian.Uint16(buf.Next(2)))
	for i := range args {
		length := int32(binary.BigEndian.Uint32(buf.Next(4)))
		if length >= 0 {
			args[i] = string(buf.Next(int(length)))
		}
	}
	return args
}
