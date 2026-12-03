package lan

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHostsAreTheAddressesCRNConnectsTo(t *testing.T) {
	got := Hosts("https://172.168.1.222:3443/crn/callback", "http://172.168.1.208:4000/v1", "", "http://router.test", "https://dv.test/x", "not a url\x7f")
	want := []string{"172.168.1.222:3443", "172.168.1.208:4000", "router.test:80", "dv.test:443"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("hosts %v, want %v", got, want)
	}
}

// macOS fails a launchd program's first connection to the local network while it checks
// the program's permission; Warm makes that first connection before any real call needs it.
func TestWarmSaysTheLocalNetworkIsOpenOnceAHostAnswers(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	var logs bytes.Buffer
	if !Warm(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)), []string{closedAddr(t), l.Addr().String()}, 3, 10*time.Millisecond) {
		t.Fatalf("not open: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "local network open") {
		t.Errorf("logged %q", logs.String())
	}
}

func TestWarmSaysHowToOpenALocalNetworkThatStaysShut(t *testing.T) {
	var logs bytes.Buffer
	if Warm(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)), []string{closedAddr(t)}, 2, 10*time.Millisecond) {
		t.Fatal("open")
	}
	for _, want := range []string{"level=WARN", "Local Network", "connection refused"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q: %s", want, logs.String())
		}
	}
}

func TestWarmWithNothingToReachSaysNothing(t *testing.T) {
	var logs bytes.Buffer
	if !Warm(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)), nil, 3, time.Millisecond) || logs.Len() != 0 {
		t.Errorf("logged %q", logs.String())
	}
}

func closedAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := l.Addr().String()
	l.Close()
	return a
}

// A network that opens after a while is logged as not open yet, then open.
func TestWarmKeepsTryingUntilTheNetworkOpens(t *testing.T) {
	addr := closedAddr(t)
	var logs bytes.Buffer
	go func() {
		time.Sleep(60 * time.Millisecond)
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return
		}
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
		t.Cleanup(func() { l.Close() })
	}()
	if !Warm(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)), []string{addr}, 50, 20*time.Millisecond) {
		t.Fatalf("not open: %s", logs.String())
	}
	for _, want := range []string{"local network not open yet", "local network open", "after="} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q: %s", want, logs.String())
		}
	}
}

// What macOS gives crn-server while it keeps the local network shut to it (3 Dec 2026:
// "tcp drop outgoing … reason: NECP"): the connection never leaves the machine.
func TestShutIsNoRouteToTheHost(t *testing.T) {
	shut := &url.Error{Op: "Get", URL: "http://172.168.1.234/api", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}}
	if !Shut(shut) {
		t.Errorf("no route to host is not read as shut: %v", shut)
	}
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	if Shut(refused) || Shut(nil) || Shut(errors.New("no route to host")) {
		t.Error("an answer from the host, or no error, is read as shut")
	}
}

func TestWaitOpenReturnsOnceTheHostAnswers(t *testing.T) {
	addr := closedAddr(t)
	go func() {
		time.Sleep(60 * time.Millisecond)
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return
		}
		t.Cleanup(func() { l.Close() })
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	var logs bytes.Buffer
	if err := WaitOpen(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)), addr, 5*time.Second, 20*time.Millisecond); err != nil {
		t.Fatalf("%v: %s", err, logs.String())
	}
	for _, want := range []string{"waiting for it to open", "local network open", addr} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q: %s", want, logs.String())
		}
	}
}

func TestWaitOpenGivesUpAfterItsLimit(t *testing.T) {
	var logs bytes.Buffer
	start := time.Now()
	err := WaitOpen(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)), closedAddr(t), 80*time.Millisecond, 20*time.Millisecond)
	if err == nil {
		t.Fatal("open")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("gave up after %s", took)
	}
	if !strings.Contains(logs.String(), "Local Network") {
		t.Errorf("does not say how to open it: %s", logs.String())
	}
}

func TestWaitOpenStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WaitOpen(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), closedAddr(t), time.Minute, 10*time.Millisecond); err == nil {
		t.Fatal("open")
	}
}
