// Package lan opens the build machine's local network to CRN's server before a real call
// needs it. macOS (Local Network privacy) fails a launchd program's first connection to a
// host on the local network with "no route to host" while it checks the program's
// permission, and lets the later ones through (26 Nov 2026: the AI Router's first calls
// after a restart, and since 5 Nov the first DV callback of six runs, which is not retried).
// Warm makes that first connection at start and says in the log whether the network is open.
package lan

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"syscall"
	"time"
)

// WaitLimit is how long a call waits for the local network to open before it gives up,
// and WaitEvery how often it looks. The network has stayed shut for 45 minutes (27 Nov)
// and opened by itself within seconds (most runs); half an hour keeps a build that has
// done its work from failing for it, and the warm-up at start looks as long.
const (
	WaitLimit = 30 * time.Minute
	WaitEvery = 15 * time.Second
)

// Shut reports whether err is a connection that never left this machine: no route to the
// host. That is what macOS gives crn-server while it keeps the local network shut to it
// (3 Dec 2026, the system log: "tcp drop outgoing … process: crn-server … reason: NECP"),
// and also what a host that does not answer on the local network gives. Either way nothing
// reached the host, so the call may be made again once the network opens.
func Shut(err error) bool {
	return errors.Is(err, syscall.EHOSTUNREACH)
}

// WaitOpen connects to addr every every until it answers, limit passes or ctx ends; nil
// means it answered. The connection is closed at once and nothing is sent.
func WaitOpen(ctx context.Context, logger *slog.Logger, addr string, limit, every time.Duration) error {
	logger.Warn("local network shut to crn-server; waiting for it to open", "host", addr, "up_to", limit.String())
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	d := net.Dialer{Timeout: 3 * time.Second}
	start := time.Now()
	for {
		c, err := d.DialContext(ctx, "tcp", addr)
		if err == nil {
			c.Close()
			logger.Info("local network open", "host", addr, "after", time.Since(start).Round(time.Second).String())
			return nil
		}
		select {
		case <-ctx.Done():
			logger.Warn("local network stayed shut to crn-server: if macOS refuses it, allow crn-server in System Settings › Privacy & Security › Local Network",
				"host", addr, "after", time.Since(start).Round(time.Second).String(), "err", err.Error())
			return fmt.Errorf("the local network stayed shut to crn-server for %s: %w", time.Since(start).Round(time.Second), err)
		case <-time.After(every):
		}
	}
}

// Hosts is host:port of each http(s) address; empty or unreadable ones are left out.
func Hosts(urls ...string) []string {
	var out []string
	for _, s := range urls {
		u, err := url.Parse(s)
		if s == "" || err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		port := u.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		out = append(out, net.JoinHostPort(u.Hostname(), port))
	}
	return out
}

// Warm connects to the hosts in turn, up to tries rounds wait apart, until one answers.
// It reports whether one did; the connection is closed at once and nothing is sent.
func Warm(ctx context.Context, logger *slog.Logger, addrs []string, tries int, wait time.Duration) bool {
	if len(addrs) == 0 {
		return true
	}
	var last error
	d := net.Dialer{Timeout: 3 * time.Second}
	start := time.Now()
	for i := 1; i <= tries; i++ {
		for _, a := range addrs {
			c, err := d.DialContext(ctx, "tcp", a)
			if err == nil {
				c.Close()
				logger.Info("local network open", "host", a, "try", i, "after", time.Since(start).Round(time.Second).String())
				return true
			}
			last = err
		}
		if i == 1 && tries > 1 {
			logger.Warn("local network not open yet; trying again", "hosts", addrs, "every", wait.String(), "err", last.Error())
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
	}
	logger.Warn("local network shut to crn-server: if macOS refuses it, allow crn-server in System Settings › Privacy & Security › Local Network",
		"hosts", addrs, "err", last.Error())
	return false
}
