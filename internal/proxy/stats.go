package proxy

import (
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Stats is the live telemetry exposed to the interactive dashboard.
type Stats struct {
	Streams   atomic.Int64
	BytesUp   atomic.Int64
	BytesDown atomic.Int64
	Blocked   atomic.Int64

	mu      sync.Mutex
	blocked map[string]int64
}

// StatsSnapshot is a point-in-time copy of proxy telemetry.
type StatsSnapshot struct {
	Streams    int64
	BytesUp    int64
	BytesDown  int64
	Blocked    int64
	TopBlocked []string
}

func (s *Stats) recordBlocked(host string) {
	s.Blocked.Add(1)
	s.mu.Lock()
	if s.blocked == nil {
		s.blocked = map[string]int64{}
	}
	s.blocked[host]++
	s.mu.Unlock()
}

func (s *Stats) Snapshot() StatsSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	var top []string
	for host := range s.blocked {
		top = append(top, host)
	}
	sort.Strings(top)
	if len(top) > 8 {
		top = top[:8]
	}
	return StatsSnapshot{
		Streams:    s.Streams.Load(),
		BytesUp:    s.BytesUp.Load(),
		BytesDown:  s.BytesDown.Load(),
		Blocked:    s.Blocked.Load(),
		TopBlocked: top,
	}
}

type countingConn struct {
	net.Conn
	up, down *atomic.Int64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.up.Add(int64(n))
	}
	return n, err
}

func (c *countingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.down.Add(int64(n))
	}
	return n, err
}

func hostOnly(hostport string) string {
	h := hostport
	if x, _, err := net.SplitHostPort(hostport); err == nil {
		h = x
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}
