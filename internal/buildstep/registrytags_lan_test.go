package buildstep

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// shutFirst is a GitLab client whose first n connections fail as macOS fails crn-server's
// while it keeps the local network shut to it (3 Dec 2026, OKR-audit build 12).
func shutFirst(n int32) (*http.Client, *atomic.Int32) {
	var dials atomic.Int32
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dials.Add(1) <= n {
			return nil, &net.OpError{Op: "dial", Net: network, Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}}, &dials
}

// swapGitLab points the package at client and wait for one test.
func swapGitLab(t *testing.T, client *http.Client, wait func(context.Context, string) error) {
	t.Helper()
	oldClient, oldWait := gitlabClient, gitlabLANWait
	gitlabClient, gitlabLANWait = client, wait
	t.Cleanup(func() { gitlabClient, gitlabLANWait = oldClient, oldWait })
}

// A build whose work is done does not fail because the local network was shut for a while:
// GitLab is asked again once it opens.
func TestGitLabIsAskedAgainOnceTheLocalNetworkOpens(t *testing.T) {
	srv := fakeGitLab(t, map[string]string{
		testRepositories + "?page=1":        `[{"id":1,"path":"fitt/x/a"}]`,
		testRepositories + "/1/tags?page=1": `[{"name":"v1"}]`,
	})
	defer srv.Close()
	client, dials := shutFirst(1)
	var waited []string
	swapGitLab(t, client, func(_ context.Context, addr string) error {
		waited = append(waited, addr)
		return nil
	})
	got, err := ReadRegistryTags(context.Background(), ImageRef{API: srv.URL, Project: "fitt/x"})
	if err != nil {
		t.Fatal(err)
	}
	if got["fitt/x/a"]["v1"] != "sha256:v1" {
		t.Errorf("got %v", got)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	if len(waited) != 1 || waited[0] != host {
		t.Errorf("waited for %v, want once for %s", waited, host)
	}
	if dials.Load() < 2 {
		t.Errorf("%d connections, want the shut one and the ones after", dials.Load())
	}
}

func TestALocalNetworkThatStaysShutIsAnError(t *testing.T) {
	srv := fakeGitLab(t, map[string]string{testRepositories + "?page=1": `[]`})
	defer srv.Close()
	client, _ := shutFirst(100)
	swapGitLab(t, client, func(context.Context, string) error { return errors.New("stayed shut") })
	_, err := ReadRegistryTags(context.Background(), ImageRef{API: srv.URL, Project: "fitt/x"})
	if err == nil || !strings.Contains(err.Error(), "no route to host") || !strings.Contains(err.Error(), "stayed shut") {
		t.Errorf("err %v, want no route to host and why it gave up", err)
	}
}

// A host that answers, even with a refusal, is not waited for.
func TestARefusedConnectionIsNotWaitedFor(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	swapGitLab(t, &http.Client{Timeout: 2 * time.Second}, func(context.Context, string) error {
		t.Error("waited for a host that refused")
		return nil
	})
	if _, err := ReadRegistryTags(context.Background(), ImageRef{API: "http://" + addr, Project: "fitt/x"}); err == nil {
		t.Error("no error from a refusing host")
	}
}

func TestTheLoginCheckWaitsForTheLocalNetworkToo(t *testing.T) {
	// It answers 404 to the login check: an answer, so the check got through.
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	client, _ := shutFirst(1)
	var waited int
	swapGitLab(t, client, func(context.Context, string) error { waited++; return nil })
	u, _ := url.Parse(srv.URL)
	_, err := RegistryLoginCanPush(context.Background(), ImageRef{API: "http://" + u.Host, Project: "fitt/x", Repository: "fitt/x/a"}, "u:p")
	if waited != 1 {
		t.Errorf("waited %d times, want 1", waited)
	}
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("err %v, want GitLab's answer", err)
	}
}
