package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/term"

	"tetherback/pkg/usbmux"
)

var (
	ErrNoSSH = errors.New("USB SSH is not available")
	ErrAuth  = errors.New("USB SSH authentication failed")
)

type sshTarget struct {
	conn   net.Conn
	client *ssh.Client
}

func dialSSH(ctx context.Context, mux *usbmux.Client, deviceID uint32, opts Options) (*sshTarget, error) {
	conn, err := mux.Connect(deviceID, 22)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoSSH, err)
	}
	cfg := &ssh.ClientConfig{
		User:            "root",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
		Auth:            sshAuthMethods(opts),
		HostKeyAlgorithms: []string{
			"ssh-rsa", "ssh-dss", "rsa-sha2-256", "rsa-sha2-512",
			"ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521",
			"ssh-ed25519",
		},
		Config: ssh.Config{
			KeyExchanges: []string{
				"diffie-hellman-group1-sha1",
				"diffie-hellman-group14-sha1",
				"diffie-hellman-group-exchange-sha1",
				"diffie-hellman-group-exchange-sha256",
				"ecdh-sha2-nistp256",
				"ecdh-sha2-nistp384",
				"ecdh-sha2-nistp521",
				"curve25519-sha256",
				"curve25519-sha256@libssh.org",
			},
			Ciphers: []string{
				"aes128-cbc", "aes256-cbc", "3des-cbc",
				"aes128-ctr", "aes192-ctr", "aes256-ctr",
				"aes128-gcm@openssh.com", "aes256-gcm@openssh.com",
				"chacha20-poly1305@openssh.com",
			},
			MACs: []string{
				"hmac-sha1", "hmac-sha1-96", "hmac-sha2-256", "hmac-sha2-512",
				"umac-64@openssh.com",
			},
		},
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	c, chans, reqs, err := ssh.NewClientConn(conn, "usbmux", cfg)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrAuth, err)
	}
	_ = conn.SetDeadline(time.Time{})
	return &sshTarget{conn: conn, client: ssh.NewClient(c, chans, reqs)}, nil
}

func sshAuthMethods(opts Options) []ssh.AuthMethod {
	var methods []ssh.AuthMethod
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		if conn, err := net.Dial("unix", sock); err == nil {
			methods = append(methods, ssh.PublicKeysCallback(agent.NewClient(conn).Signers))
		}
	}
	home, _ := os.UserHomeDir()
	for _, name := range []string{"id_ed25519", "id_rsa", "id_ecdsa"} {
		p := filepath.Join(home, ".ssh", name)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		key, err := ssh.ParsePrivateKey(data)
		if err == nil {
			methods = append(methods, ssh.PublicKeys(key))
		}
	}
	if opts.Password != "" {
		methods = append(methods, ssh.Password(opts.Password))
	}
	return methods
}

func promptPassword(opts Options) (string, error) {
	if opts.PromptPassword != nil {
		return opts.PromptPassword()
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", errors.New("SSH root password required; pass --ssh-password or run interactively")
	}
	fmt.Fprint(os.Stderr, "device root SSH password: ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (s *sshTarget) Close() error {
	if s.client != nil {
		_ = s.client.Close()
	}
	if s.conn != nil {
		return s.conn.Close()
	}
	return nil
}

func (s *sshTarget) run(ctx context.Context, cmd string) (string, error) {
	type result struct {
		out []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		sess, err := s.client.NewSession()
		if err != nil {
			ch <- result{nil, err}
			return
		}
		defer sess.Close()
		out, err := sess.CombinedOutput(cmd)
		ch <- result{out, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-ch:
		return string(r.out), r.err
	}
}

func (s *sshTarget) runOK(ctx context.Context, cmd string) (string, error) {
	out, err := s.run(ctx, cmd)
	if err != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = err.Error()
		}
		return out, fmt.Errorf("%s: %s", cmd, msg)
	}
	return out, nil
}

func (s *sshTarget) mkdirAll(ctx context.Context, path string) error {
	_, err := s.runOK(ctx, "mkdir -p "+shellQuote(path))
	return err
}

func (s *sshTarget) upload(ctx context.Context, path string, data []byte, mode os.FileMode) error {
	sess, err := s.client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdin = bytes.NewReader(data)
	if err := sess.Run("cat > " + shellQuote(path)); err != nil {
		return fmt.Errorf("upload %s: %w", path, err)
	}
	if mode != 0 {
		_, err = s.runOK(ctx, fmt.Sprintf("chmod %o %s", uint32(mode.Perm()), shellQuote(path)))
	}
	return err
}

func (s *sshTarget) chmod(ctx context.Context, path string, mode os.FileMode) error {
	_, err := s.runOK(ctx, fmt.Sprintf("chmod %o %s", uint32(mode.Perm()), shellQuote(path)))
	return err
}

func (s *sshTarget) chown(ctx context.Context, path, owner string) error {
	_, err := s.runOK(ctx, "chown "+owner+" "+shellQuote(path))
	return err
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
