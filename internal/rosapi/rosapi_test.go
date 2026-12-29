package rosapi_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi"
	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi/rosapitest"
)

func TestSentenceRoundTripAllLengthClasses(t *testing.T) {
	// One word per length encoding: 1, 2, 3 and 4 bytes.
	words := []string{"!re", strings.Repeat("a", 0x7F), strings.Repeat("b", 0x80), strings.Repeat("c", 0x3FFF),
		strings.Repeat("d", 0x4000), strings.Repeat("e", 0x1FFFFF), strings.Repeat("f", 0x200000)}
	b := rosapi.EncodeSentence(words)
	got, err := rosapi.ReadSentence(bufio.NewReader(bytes.NewReader(b)))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(words) {
		t.Fatalf("got %d words, want %d", len(got), len(words))
	}
	for i := range words {
		if got[i] != words[i] {
			t.Fatalf("word %d: length %d, want %d", i, len(got[i]), len(words[i]))
		}
	}
}

func dial(t *testing.T, port, pass string) (*rosapi.Conn, error) {
	t.Helper()
	c, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return rosapi.New(ctx, c, "alice", pass)
}

func TestLoginFailureIsTheDevicesMessage(t *testing.T) {
	port := rosapitest.Start(t, &rosapitest.Server{Pass: "pw"}, nil)
	_, err := dial(t, port, "wrong")
	var re *rosapi.Error
	if !errors.As(err, &re) || !strings.Contains(re.Message, "invalid user name or password") {
		t.Fatalf("got %v", err)
	}
}

func TestListenDeliversChangesAndCancels(t *testing.T) {
	srv := &rosapitest.Server{Pass: "pw"}
	port := rosapitest.Start(t, srv, nil)
	a, err := dial(t, port, "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan rosapi.Reply, 4)
	done := make(chan error, 1)
	go func() { done <- a.Listen(ctx, "interface", func(r rosapi.Reply) { got <- r }) }()
	srv.WaitListening(t, "interface", 1)

	srv.Push("interface", ".id=*1", "name=ether1", "running=false")
	select {
	case r := <-got:
		if r.Type != "!re" || r.Attrs["name"] != "ether1" || r.Attrs["running"] != "false" || r.Attrs[".id"] != "*1" {
			t.Fatalf("got %+v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no change delivered")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Listen after cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Listen did not return after cancel")
	}
	srv.WaitListening(t, "interface", 0)
	// The session is still usable.
	if _, err := a.Run(context.Background(), "/system/identity/print"); err != nil {
		t.Fatal(err)
	}
}

func TestListenRefusedReturnsTheTrap(t *testing.T) {
	srv := &rosapitest.Server{Pass: "pw", NoListen: map[string]bool{"system/identity": true}}
	port := rosapitest.Start(t, srv, nil)
	a, err := dial(t, port, "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	err = a.Listen(context.Background(), "system/identity", func(rosapi.Reply) { t.Error("unexpected change") })
	var re *rosapi.Error
	if !errors.As(err, &re) || !strings.Contains(re.Message, "follow-only") {
		t.Fatalf("got %v", err)
	}
}

func TestListenEndsWhenTheSessionDrops(t *testing.T) {
	srv := &rosapitest.Server{Pass: "pw"}
	port := rosapitest.Start(t, srv, nil)
	a, err := dial(t, port, "pw")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.Listen(context.Background(), "interface", func(rosapi.Reply) {}) }()
	srv.WaitListening(t, "interface", 1)
	a.Close()
	select {
	case err := <-done:
		if !errors.Is(err, rosapi.ErrClosed) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Listen did not return")
	}
}
