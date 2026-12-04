package libvirtclient

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// sshServer is an in-process SSH server that accepts one client key, echoes
// on every channel to a Unix socket, and reports each session that ends.
type sshServer struct {
	addr    string
	keyFile string
	known   string
	ended   chan struct{}
}

func newSSHServer(t *testing.T) *sshServer {
	t.Helper()
	dir := t.TempDir()

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	clientPub, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(clientPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "id")
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	authorized, err := ssh.NewPublicKey(clientPub)
	if err != nil {
		t.Fatal(err)
	}

	config := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if string(key.Marshal()) == string(authorized.Marshal()) {
				return nil, nil
			}
			return nil, io.EOF
		},
	}
	config.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	known := filepath.Join(dir, "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize(ln.Addr().String())}, hostSigner.PublicKey())
	if err := os.WriteFile(known, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := &sshServer{addr: ln.Addr().String(), keyFile: keyFile, known: known, ended: make(chan struct{}, 16)}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sc, chans, reqs, err := ssh.NewServerConn(nc, config)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				go func() {
					for nch := range chans {
						if nch.ChannelType() != "direct-streamlocal@openssh.com" {
							_ = nch.Reject(ssh.UnknownChannelType, "")
							continue
						}
						ch, chReqs, err := nch.Accept()
						if err != nil {
							continue
						}
						go ssh.DiscardRequests(chReqs)
						go func() { _, _ = io.Copy(ch, ch); _ = ch.Close() }()
					}
				}()
				_ = sc.Wait()
				s.ended <- struct{}{}
			}()
		}
	}()
	return s
}

func (s *sshServer) uri(t *testing.T) *url.URL {
	t.Helper()
	u, err := url.Parse("qemu+libssh://caplv@" + s.addr + "/system?keyfile=" + s.keyFile +
		"&known_hosts=" + s.known + "&sshauth=privkey")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSSHDialerCloseEndsTheSession(t *testing.T) {
	srv := newSSHServer(t)
	d, err := sshDialerForURI(srv.uri(t))
	if err != nil || d == nil {
		t.Fatalf("sshDialerForURI = %v, %v; want a dialer", d, err)
	}

	for i := 0; i < 3; i++ {
		conn, err := d.Dial()
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		if _, err := conn.Write([]byte("ping")); err != nil {
			t.Fatalf("Write: %v", err)
		}
		buf := make([]byte, 4)
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
			t.Fatalf("Read = %q, %v; want ping", buf, err)
		}
		if err := conn.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		select {
		case <-srv.ended:
		case <-time.After(5 * time.Second):
			t.Fatalf("connection %d: the SSH session is still open after Close", i+1)
		}
	}
}

func TestSSHDialerRefusesAnUnknownHostKey(t *testing.T) {
	srv := newSSHServer(t)
	if err := os.WriteFile(srv.known, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := sshDialerForURI(srv.uri(t))
	if err != nil || d == nil {
		t.Fatalf("sshDialerForURI = %v, %v; want a dialer", d, err)
	}
	if conn, err := d.Dial(); err == nil {
		_ = conn.Close()
		t.Fatal("Dial succeeded with an empty known_hosts; want a host key error")
	}
}

func TestSSHDialerForURILeavesOtherURIsToGoLibvirt(t *testing.T) {
	srv := newSSHServer(t)
	base := "?keyfile=" + srv.keyFile + "&known_hosts=" + srv.known
	for _, raw := range []string{
		"qemu:///system",
		"qemu+ssh://caplv@host/system" + base + "&sshauth=privkey",
		"qemu+tls://host/system",
		"qemu+libssh://caplv@host/system" + base + "&sshauth=agent",
		"qemu+libssh://caplv@host/system" + base + "&sshauth=privkey,agent",
		"qemu+libssh://caplv@host/system" + base,
		"qemu+libssh://caplv@host/system?known_hosts=" + srv.known + "&sshauth=privkey",
		"qemu+libssh://caplv@host/system" + base + "&sshauth=privkey&known_hosts_verify=auto",
		"qemu+libssh://caplv@host/system" + base + "&sshauth=privkey&mode=direct",
		"qemu+libssh://caplv:secret@host/system" + base + "&sshauth=privkey",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if d, err := sshDialerForURI(u); d != nil || err != nil {
			t.Errorf("sshDialerForURI(%s) = %v, %v; want nil, nil", raw, d, err)
		}
	}
}

func TestSSHDialerForURIDefaults(t *testing.T) {
	srv := newSSHServer(t)
	u, err := url.Parse("qemu+libssh2://caplv@example.test/system?keyfile=" + srv.keyFile +
		"&known_hosts_verify=ignore&sshauth=privkey")
	if err != nil {
		t.Fatal(err)
	}
	d, err := sshDialerForURI(u)
	if err != nil || d == nil {
		t.Fatalf("sshDialerForURI = %v, %v; want a dialer", d, err)
	}
	if d.addr != "example.test:22" || d.socket != sshDefaultSocket || d.config.User != "caplv" {
		t.Errorf("dialer = %s %s %s; want example.test:22 %s caplv", d.addr, d.socket, d.config.User, sshDefaultSocket)
	}
}
