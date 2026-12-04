package libvirtclient

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"os/user"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// go-libvirt's libssh dialer (socket/dialers/gossh.go) opens an SSH client,
// opens a channel to libvirt's socket through it, and returns only the
// channel. Disconnect closes the channel, never the SSH client, so every
// libvirt connection leaves an SSH session open on the libvirt host until
// the provider restarts. sshDialer makes the same connection, and closing it
// closes the SSH client too.

const (
	sshDefaultPort    = "22"
	sshDefaultSocket  = "/var/run/libvirt/libvirt-sock" // as go-libvirt
	sshDefaultTimeout = 20 * time.Second                // as go-libvirt
)

// sshDialer implements go-libvirt's socket.Dialer.
type sshDialer struct {
	addr   string
	socket string
	config *ssh.ClientConfig
}

// sshConn is the channel to libvirt's socket; Close also closes the SSH
// client it runs in.
type sshConn struct {
	net.Conn
	client *ssh.Client
}

func (c *sshConn) Close() error {
	err := c.Conn.Close()
	if cerr := c.client.Close(); err == nil {
		err = cerr
	}
	return err
}

func (d *sshDialer) Dial() (net.Conn, error) {
	client, err := ssh.Dial("tcp", d.addr, d.config)
	if err != nil {
		return nil, err
	}
	conn, err := client.Dial("unix", d.socket)
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("failed to connect to remote libvirt socket %s: %w", d.socket, err)
	}
	return &sshConn{Conn: conn, client: client}, nil
}

// sshDialerForURI returns a dialer for a libssh URI that authenticates with a
// key file (sshauth=privkey) and checks the host key against a known_hosts
// file, or skips the check with known_hosts_verify=ignore. It returns nil for
// any other URI: go-libvirt's own dialer is used then, with its behaviour.
func sshDialerForURI(u *url.URL) (*sshDialer, error) {
	scheme := strings.SplitN(u.Scheme, "+", 2)
	if len(scheme) != 2 || (scheme[1] != "libssh" && scheme[1] != "libssh2") {
		return nil, nil
	}
	q := u.Query()
	for k := range q {
		switch k {
		case "keyfile", "known_hosts", "known_hosts_verify", "sshauth", "socket", "name":
		default:
			return nil, nil
		}
	}
	if _, ok := u.User.Password(); ok || q.Get("sshauth") != "privkey" || q.Get("keyfile") == "" {
		return nil, nil
	}

	key, err := os.ReadFile(q.Get("keyfile"))
	if err != nil {
		return nil, fmt.Errorf("failed to read ssh key %v: %w", q.Get("keyfile"), err)
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("failed to parse ssh key %v: %w", q.Get("keyfile"), err)
	}

	var hostKey ssh.HostKeyCallback
	switch q.Get("known_hosts_verify") {
	case "", "normal":
		if q.Get("known_hosts") == "" {
			return nil, nil
		}
		hostKey, err = knownhosts.New(q.Get("known_hosts"))
		if err != nil {
			return nil, fmt.Errorf("failed to read known hosts %v: %w", q.Get("known_hosts"), err)
		}
	case "ignore":
		hostKey = ssh.InsecureIgnoreHostKey() //nolint:gosec // asked for by the URI
	default:
		return nil, nil
	}

	username := u.User.Username()
	if username == "" {
		if current, err := user.Current(); err == nil {
			username = current.Username
		}
	}
	port := u.Port()
	if port == "" {
		port = sshDefaultPort
	}
	socket := q.Get("socket")
	if socket == "" {
		socket = sshDefaultSocket
	}
	return &sshDialer{
		addr:   net.JoinHostPort(u.Hostname(), port),
		socket: socket,
		config: &ssh.ClientConfig{
			User:            username,
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
			HostKeyCallback: hostKey,
			Timeout:         sshDefaultTimeout,
		},
	}, nil
}
