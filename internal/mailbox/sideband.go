package mailbox

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// SidebandEnvVar is the environment variable carrying the Unix domain socket
// path of an active [SidebandServer] so child MCP servers (`_mcp-cine`) can
// forward tool execution phases, PGIDs, output activity, and ATIF milestones
// directly into their parent [Supervisor] without spending LLM turns.
const SidebandEnvVar = "CHARNESS_SUPERVISOR_SOCK"

const maxSidebandLineBytes = 8 << 10

type sidebandMsg struct {
	Op     string `json:"op"`
	PGID   int    `json:"pgid,omitempty"`
	Bytes  int    `json:"bytes,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Detail string `json:"detail,omitempty"`
	Status string `json:"status,omitempty"`
	Force  bool   `json:"force,omitempty"`
}

// SidebandServer listens on a private (0700-dir) Unix domain socket and
// forwards newline-delimited [sidebandMsg] packets from child processes into
// an [ActivityReporter] (typically a [Supervisor]).
type SidebandServer struct {
	dir  string
	sock string
	ln   net.Listener
	rep  ActivityReporter

	wg   sync.WaitGroup
	once sync.Once
}

// StartSidebandServer creates a short private temp directory under `/tmp` (so
// socket paths stay well within the 108-byte `sun_path` Unix socket limit) and
// begins serving activity packets into rep until [SidebandServer.Close] is called.
func StartSidebandServer(rep ActivityReporter) (*SidebandServer, error) {
	if rep == nil {
		return nil, fmt.Errorf("%w: nil activity reporter", ErrInvalid)
	}
	// Force /tmp base so deeply nested TMPDIRs never exceed Unix sun_path (~108B).
	dir, err := os.MkdirTemp("/tmp", "ch2g-sb-*")
	if err != nil {
		dir, err = os.MkdirTemp("", "ch2g-sb-*")
		if err != nil {
			return nil, fmt.Errorf("mailbox: create sideband dir: %w", err)
		}
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("mailbox: chmod sideband dir: %w", err)
	}
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("mailbox: listen sideband %s: %w", sock, err)
	}
	_ = os.Chmod(sock, 0o600)
	srv := &SidebandServer{
		dir:  dir,
		sock: sock,
		ln:   ln,
		rep:  rep,
	}
	srv.wg.Go(srv.acceptLoop)
	return srv, nil
}

// SocketPath returns the filesystem path of the Unix domain socket.
func (s *SidebandServer) SocketPath() string { return s.sock }

func (s *SidebandServer) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Go(func() {
			defer func() { _ = conn.Close() }()
			s.serveConn(conn)
		})
	}
}

func (s *SidebandServer) serveConn(conn net.Conn) {
	br := bufio.NewReaderSize(conn, 4<<10)
	for {
		line, tooLong, err := readBoundedSidebandLine(br, maxSidebandLineBytes)
		if !tooLong && len(bytes.TrimSpace(line)) > 0 {
			var m sidebandMsg
			if json.Unmarshal(line, &m) == nil {
				s.dispatch(m)
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *SidebandServer) dispatch(m sidebandMsg) {
	switch m.Op {
	case "set_pgid":
		s.rep.SetPGID(m.PGID)
	case "touch_output":
		s.rep.TouchOutput(m.Bytes)
	case "touch_model":
		s.rep.TouchModel(m.Detail)
	case "enter_tool":
		s.rep.EnterTool(m.Tool, m.Detail)
	case "exit_tool":
		s.rep.ExitTool(m.Tool)
	case "milestone":
		s.rep.Milestone(m.Status, m.Force)
	}
}

func readBoundedSidebandLine(br *bufio.Reader, limit int) (line []byte, tooLong bool, err error) {
	var buf []byte
	for {
		chunk, rErr := br.ReadSlice('\n')
		if len(buf)+len(chunk) > limit {
			tooLong = true
		} else {
			buf = append(buf, chunk...)
		}
		if errors.Is(rErr, bufio.ErrBufferFull) {
			continue
		}
		if tooLong {
			buf = nil
		}
		return buf, tooLong, rErr
	}
}

// Close stops accepting connections, waits for active client handlers, and
// removes the temporary socket directory. It is idempotent.
func (s *SidebandServer) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.once.Do(func() {
		closeErr = s.ln.Close()
		s.wg.Wait()
		_ = os.RemoveAll(s.dir)
	})
	return closeErr
}

// SidebandClient forwards [ActivityReporter] calls over a Unix domain socket to
// a parent [SidebandServer]. Write errors are silently ignored (fail-open on
// telemetry) so a transient socket hiccup never crashes an MCP tool response.
type SidebandClient struct {
	sock string
	mu   sync.Mutex
	conn net.Conn
}

// DialSidebandFromEnv returns a connected [SidebandClient] when
// `CHARNESS_SUPERVISOR_SOCK` is set in the process environment, or nil when
// unset.
func DialSidebandFromEnv() *SidebandClient {
	return NewSidebandClient(os.Getenv(SidebandEnvVar))
}

// NewSidebandClient constructs a lazy-reconnecting [SidebandClient] targeting
// sockPath. Returns nil if sockPath is empty.
func NewSidebandClient(sockPath string) *SidebandClient {
	p := strings.TrimSpace(sockPath)
	if p == "" {
		return nil
	}
	return &SidebandClient{sock: p}
}

func (c *SidebandClient) send(m sidebandMsg) {
	if c == nil || c.sock == "" {
		return
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return
	}
	raw = append(raw, '\n')

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		conn, dErr := net.DialTimeout("unix", c.sock, 250*time.Millisecond)
		if dErr != nil {
			return
		}
		c.conn = conn
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
	if _, err := c.conn.Write(raw); err != nil && !errors.Is(err, io.ErrShortWrite) {
		_ = c.conn.Close()
		c.conn = nil
	}
}

// SetPGID implements [ActivityReporter].
func (c *SidebandClient) SetPGID(pgid int) {
	c.send(sidebandMsg{Op: "set_pgid", PGID: pgid})
}

// TouchOutput implements [ActivityReporter].
func (c *SidebandClient) TouchOutput(n int) {
	if n > 0 {
		c.send(sidebandMsg{Op: "touch_output", Bytes: n})
	}
}

// TouchModel implements [ActivityReporter].
func (c *SidebandClient) TouchModel(detail string) {
	c.send(sidebandMsg{Op: "touch_model", Detail: clipUTF8(detail, 256)})
}

// EnterTool implements [ActivityReporter].
func (c *SidebandClient) EnterTool(toolName, detail string) {
	c.send(sidebandMsg{Op: "enter_tool", Tool: clipUTF8(toolName, 128), Detail: clipUTF8(detail, 256)})
}

// ExitTool implements [ActivityReporter].
func (c *SidebandClient) ExitTool(toolName string) {
	c.send(sidebandMsg{Op: "exit_tool", Tool: clipUTF8(toolName, 128)})
}

// Milestone implements [ActivityReporter].
func (c *SidebandClient) Milestone(status string, force bool) {
	c.send(sidebandMsg{Op: "milestone", Status: clipUTF8(status, MaxStatusBytes), Force: force})
}

// Close closes any open Unix socket connection.
func (c *SidebandClient) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	return err
}
