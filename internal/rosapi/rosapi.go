// Package rosapi speaks the RouterOS API protocol (api, api-ssl; tcp/8728,
// tcp/8729). The agent uses it only for what REST cannot do: "listen", which
// pushes a sentence for every change of a menu's records.
//
// A sentence is a list of words ending in an empty word. A word is its length,
// encoded in one to five bytes, then its bytes. Replies carry the tag of the
// command they answer, so several commands can run on one connection.
package rosapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
)

// Reply is one sentence from the device: its type ("!re", "!done", "!trap",
// "!fatal", "!empty"), its tag and its attributes ("=name=value", without
// the leading "=").
type Reply struct {
	Type  string
	Tag   string
	Attrs map[string]string
}

// Error is a "!trap" or "!fatal" answer.
type Error struct {
	Type, Message string
	Category      string
}

func (e *Error) Error() string {
	if e.Category != "" {
		return fmt.Sprintf("routeros api %s (category %s): %s", e.Type, e.Category, e.Message)
	}
	return fmt.Sprintf("routeros api %s: %s", e.Type, e.Message)
}

// ErrClosed is returned once the connection is gone.
var ErrClosed = errors.New("routeros api: connection closed")

// Conn is one logged-in API session. It is safe for concurrent use.
type Conn struct {
	c  net.Conn
	r  *bufio.Reader
	wm sync.Mutex

	mu     sync.Mutex
	next   int
	tags   map[string]chan Reply
	err    error
	closed chan struct{}
}

// New starts a session on an open connection (plain or TLS) and logs in.
// It closes c if the login fails.
func New(ctx context.Context, c net.Conn, user, pass string) (*Conn, error) {
	a := &Conn{c: c, r: bufio.NewReader(c), tags: map[string]chan Reply{}, closed: make(chan struct{})}
	go a.readLoop()
	stop := context.AfterFunc(ctx, func() { a.Close() })
	defer stop()
	if _, err := a.Run(ctx, "/login", "=name="+user, "=password="+pass); err != nil {
		a.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return a, nil
}

// Close ends the session.
func (a *Conn) Close() error {
	a.fail(ErrClosed)
	return nil
}

// Done is closed when the session ends.
func (a *Conn) Done() <-chan struct{} { return a.closed }

// Err reports why the session ended.
func (a *Conn) Err() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

// fail records why the session ends and closes the connection. The reader
// then stops and closes the reply channels: it is their only sender, so it is
// the only one that may close them.
func (a *Conn) fail(err error) {
	a.mu.Lock()
	if a.err == nil {
		a.err = err
	}
	a.mu.Unlock()
	a.c.Close()
}

// finish runs when the reader stops.
func (a *Conn) finish(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err == nil {
		a.err = err
	}
	for _, ch := range a.tags {
		close(ch)
	}
	a.tags = nil
	close(a.closed)
}

// start sends a command with a fresh tag and returns the channel its replies
// arrive on. The channel is closed after "!done" or when the session ends.
func (a *Conn) start(words ...string) (string, <-chan Reply, error) {
	a.mu.Lock()
	if a.err != nil {
		a.mu.Unlock()
		return "", nil, a.err
	}
	a.next++
	tag := strconv.Itoa(a.next)
	ch := make(chan Reply, 64)
	a.tags[tag] = ch
	a.mu.Unlock()
	if err := a.write(append(words, ".tag="+tag)); err != nil {
		a.fail(err)
		return "", nil, err
	}
	return tag, ch, nil
}

// Run sends a command and collects its "!re" replies until "!done".
func (a *Conn) Run(ctx context.Context, words ...string) ([]Reply, error) {
	_, ch, err := a.start(words...)
	if err != nil {
		return nil, err
	}
	var out []Reply
	var trap error
	for {
		select {
		case <-ctx.Done():
			// The reader must never block on this tag.
			go func() {
				for range ch {
				}
			}()
			return nil, ctx.Err()
		case r, ok := <-ch:
			if !ok {
				if trap != nil {
					return nil, trap
				}
				if e := a.Err(); e != nil {
					return nil, e
				}
				return out, nil
			}
			switch r.Type {
			case "!re":
				out = append(out, r)
			case "!trap", "!fatal":
				if trap == nil {
					trap = replyError(r)
				}
			}
		}
	}
}

// Listen runs "<menu>/listen" until ctx ends, calling fn for every record that
// changes. RouterOS sends the record's properties; a removed record carries
// ".dead=yes". Listen returns nil when ctx ends, and the device's error when
// it refuses the command (no such menu, or no listen in it).
func (a *Conn) Listen(ctx context.Context, menu string, fn func(Reply)) error {
	return a.Stream(ctx, fn, "/"+strings.Trim(menu, "/")+"/listen")
}

// Stream runs a command that answers until it is cancelled, such as listen,
// "print =interval=1" or "monitor-traffic", and calls fn for each "!re", and
// for "!empty", which newer RouterOS sends for a print that found nothing.
// It returns nil when ctx ends or the command finishes, and the device's
// error when it refuses the command.
func (a *Conn) Stream(ctx context.Context, fn func(Reply), words ...string) error {
	tag, ch, err := a.start(words...)
	if err != nil {
		return err
	}
	cancelled := false
	for {
		select {
		case <-ctx.Done():
			if !cancelled {
				cancelled = true
				// The device answers "!trap interrupted" and then "!done".
				go a.Run(context.Background(), "/cancel", "=tag="+tag) //nolint:errcheck
			}
			ctx = context.Background() // keep draining until "!done"
		case r, ok := <-ch:
			if !ok {
				if cancelled {
					return nil
				}
				if e := a.Err(); e != nil {
					return e
				}
				return nil
			}
			switch r.Type {
			case "!re", "!empty":
				if !cancelled {
					fn(r)
				}
			case "!trap", "!fatal":
				if !cancelled {
					// Drain to "!done" so the tag is freed.
					go func() {
						for range ch {
						}
					}()
					return replyError(r)
				}
			}
		}
	}
}

func replyError(r Reply) error {
	return &Error{Type: r.Type, Message: r.Attrs["message"], Category: r.Attrs["category"]}
}

func (a *Conn) readLoop() {
	for {
		words, err := ReadSentence(a.r)
		if err != nil {
			a.finish(err)
			return
		}
		if len(words) == 0 {
			continue
		}
		r := Reply{Type: words[0], Attrs: map[string]string{}}
		for _, w := range words[1:] {
			switch {
			case strings.HasPrefix(w, ".tag="):
				r.Tag = w[len(".tag="):]
			case strings.HasPrefix(w, "="):
				k, v, _ := strings.Cut(w[1:], "=")
				r.Attrs[k] = v
			default:
				// .section and other API words: keep them visible.
				k, v, _ := strings.Cut(w, "=")
				r.Attrs[k] = v
			}
		}
		if r.Type == "!fatal" {
			// "!fatal" carries its reason as a bare word, and ends the session.
			msg := ""
			if len(words) > 1 {
				msg = words[1]
			}
			a.fail(&Error{Type: r.Type, Message: msg})
			a.finish(nil)
			return
		}
		a.mu.Lock()
		ch := a.tags[r.Tag]
		if r.Type == "!done" {
			delete(a.tags, r.Tag)
		}
		a.mu.Unlock()
		if ch == nil {
			continue
		}
		ch <- r
		if r.Type == "!done" {
			close(ch)
		}
	}
}

func (a *Conn) write(words []string) error {
	a.wm.Lock()
	defer a.wm.Unlock()
	_, err := a.c.Write(EncodeSentence(words))
	return err
}

// EncodeSentence encodes words as one sentence, ending in the empty word.
func EncodeSentence(words []string) []byte {
	var b []byte
	for _, w := range words {
		b = appendLen(b, len(w))
		b = append(b, w...)
	}
	return append(b, 0)
}

// appendLen encodes a word length the way the API protocol does.
func appendLen(b []byte, n int) []byte {
	switch {
	case n < 0x80:
		return append(b, byte(n))
	case n < 0x4000:
		return append(b, byte(n>>8)|0x80, byte(n))
	case n < 0x200000:
		return append(b, byte(n>>16)|0xC0, byte(n>>8), byte(n))
	case n < 0x10000000:
		return append(b, byte(n>>24)|0xE0, byte(n>>16), byte(n>>8), byte(n))
	default:
		return append(b, 0xF0, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
}

func readLen(r *bufio.Reader) (int, error) {
	c, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	var extra int
	n := int(c)
	switch {
	case c&0x80 == 0:
		return n, nil
	case c&0xC0 == 0x80:
		n, extra = n&0x3F, 1
	case c&0xE0 == 0xC0:
		n, extra = n&0x1F, 2
	case c&0xF0 == 0xE0:
		n, extra = n&0x0F, 3
	case c == 0xF0:
		n, extra = 0, 4
	default:
		return 0, fmt.Errorf("routeros api: bad length byte %#x", c)
	}
	for range extra {
		c, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		n = n<<8 | int(c)
	}
	return n, nil
}

// maxWord caps one word, so a broken peer cannot make the agent allocate
// without bound.
const maxWord = 16 << 20

// ReadSentence reads one sentence.
func ReadSentence(r *bufio.Reader) ([]string, error) {
	var words []string
	for {
		n, err := readLen(r)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return words, nil
		}
		if n > maxWord {
			return nil, fmt.Errorf("routeros api: word of %d bytes", n)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		words = append(words, string(buf))
	}
}
