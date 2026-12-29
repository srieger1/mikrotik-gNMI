// Package rosapitest is a fake RouterOS API server for tests: login, listen,
// cancel, and pushes the test sends.
package rosapitest

import (
	"bufio"
	"crypto/tls"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi"
)

// Server accepts API sessions. Pass is the password every user must give.
// Menus in NoListen answer listen the way RouterOS singletons do.
type Server struct {
	Pass     string
	NoListen map[string]bool

	lis net.Listener

	mu      sync.Mutex
	conns   []*conn
	changed chan struct{}
	section int
}

type conn struct {
	c       net.Conn
	wm      sync.Mutex
	mu      sync.Mutex
	listens map[string]string // tag -> menu
}

func (c *conn) send(words ...string) {
	c.wm.Lock()
	defer c.wm.Unlock()
	c.c.Write(rosapi.EncodeSentence(words))
}

// Start listens on 127.0.0.1, with TLS when cert is not nil. It returns the port.
func Start(t *testing.T, s *Server, cert *tls.Certificate) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if cert != nil {
		lis = tls.NewListener(lis, &tls.Config{Certificates: []tls.Certificate{*cert}})
	}
	s.lis = lis
	s.changed = make(chan struct{}, 1)
	t.Cleanup(func() { lis.Close() })
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	_, port, _ := net.SplitHostPort(lis.Addr().String())
	return port
}

func (s *Server) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *Server) serve(nc net.Conn) {
	c := &conn{c: nc, listens: map[string]string{}}
	defer func() {
		nc.Close()
		s.mu.Lock()
		for i, x := range s.conns {
			if x == c {
				s.conns = append(s.conns[:i], s.conns[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
		s.notify()
	}()
	r := bufio.NewReader(nc)
	loggedIn := false
	for {
		words, err := rosapi.ReadSentence(r)
		if err != nil {
			return
		}
		if len(words) == 0 {
			continue
		}
		attrs := map[string]string{}
		tag := ""
		for _, w := range words[1:] {
			if v, ok := strings.CutPrefix(w, ".tag="); ok {
				tag = v
			} else if k, v, ok := strings.Cut(strings.TrimPrefix(w, "="), "="); ok {
				attrs[k] = v
			}
		}
		cmd := words[0]
		switch {
		case cmd == "/login":
			if attrs["password"] != s.Pass {
				c.send("!trap", "=message=invalid user name or password (6)", ".tag="+tag)
				c.send("!done", ".tag="+tag)
				continue
			}
			loggedIn = true
			s.mu.Lock()
			s.conns = append(s.conns, c)
			s.mu.Unlock()
			c.send("!done", ".tag="+tag)
		case !loggedIn:
			c.send("!fatal", "not logged in")
			return
		case strings.HasSuffix(cmd, "/listen"):
			menu := strings.Trim(strings.TrimSuffix(cmd, "/listen"), "/")
			if s.NoListen[menu] {
				c.send("!trap", "=message=unknown parameter follow-only", ".tag="+tag)
				c.send("!done", ".tag="+tag)
				continue
			}
			c.mu.Lock()
			c.listens[tag] = menu
			c.mu.Unlock()
			s.notify()
		case strings.HasSuffix(cmd, "/print") && attrs["interval"] != "":
			// A print that repeats: Section sends its records.
			c.mu.Lock()
			c.listens[tag] = "print:" + strings.Trim(strings.TrimSuffix(cmd, "/print"), "/")
			c.mu.Unlock()
			s.notify()
		case cmd == "/cancel":
			c.mu.Lock()
			_, ok := c.listens[attrs["tag"]]
			delete(c.listens, attrs["tag"])
			c.mu.Unlock()
			if ok {
				c.send("!trap", "=category=2", "=message=interrupted", ".tag="+attrs["tag"])
				c.send("!done", ".tag="+attrs["tag"])
			}
			c.send("!done", ".tag="+tag)
			s.notify()
		default:
			c.send("!done", ".tag="+tag)
		}
	}
}

// Listening returns how many listens are running on menu, over all sessions.
// "print:<menu>" counts the repeating prints of menu.
func (s *Server) Listening(menu string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.conns {
		c.mu.Lock()
		for _, m := range c.listens {
			if m == menu {
				n++
			}
		}
		c.mu.Unlock()
	}
	return n
}

// WaitListening waits until n listens run on menu.
func (s *Server) WaitListening(t *testing.T, menu string, n int) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for s.Listening(menu) != n {
		select {
		case <-s.changed:
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatalf("want %d listens on %s, have %d", n, menu, s.Listening(menu))
		}
	}
}

// Push sends a changed record to every listen on menu. Attrs are "key=value".
func (s *Server) Push(menu string, attrs ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		c.mu.Lock()
		for tag, m := range c.listens {
			if m != menu {
				continue
			}
			words := []string{"!re"}
			for _, a := range attrs {
				words = append(words, "="+a)
			}
			c.send(append(words, ".tag="+tag)...)
		}
		c.mu.Unlock()
	}
}

// Section sends one print section to every repeating print of menu: one "!re"
// per record, each record a list of "key=value", or "!empty" for none.
func (s *Server) Section(menu string, records ...[]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.section++
	sec := ".section=" + strconv.Itoa(s.section)
	for _, c := range s.conns {
		c.mu.Lock()
		for tag, m := range c.listens {
			if m != "print:"+menu {
				continue
			}
			if len(records) == 0 {
				c.send("!empty", ".tag="+tag)
			}
			for _, rec := range records {
				words := []string{"!re"}
				for _, a := range rec {
					words = append(words, "="+a)
				}
				c.send(append(words, sec, ".tag="+tag)...)
			}
		}
		c.mu.Unlock()
	}
}
