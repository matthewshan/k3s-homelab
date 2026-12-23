package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	logBufferLines = 300
	// How long to wait for the first output line of a command, and how long
	// the output must stay quiet before the reply counts as complete.
	firstLineWait = 3 * time.Second
	quietWait     = 500 * time.Millisecond
	maxReplyWait  = 8 * time.Second
	maxReplyLines = 400
)

// Console keeps one SSH session open to an itzg remote console. The console
// broadcasts every line the server prints to every session, and serialises
// input line by line, so this session can share the console with others
// (Bedrockifier's backup session, for example).
type Console struct {
	cfg *ServerConfig
	log *slog.Logger

	mu        sync.Mutex
	stdin     interface{ Write([]byte) (int, error) }
	connected bool
	lastErr   string
	hostKey   ssh.PublicKey // trusted on first use, kept for the process lifetime

	runMu sync.Mutex // one command at a time per server

	subMu   sync.Mutex
	subs    map[chan string]struct{}
	history []string // ring of recent lines
}

func NewConsole(cfg *ServerConfig, log *slog.Logger) *Console {
	return &Console{cfg: cfg, log: log.With("server", cfg.ID), subs: map[chan string]struct{}{}}
}

type ConsoleStatus struct {
	Connected bool   `json:"connected"`
	Error     string `json:"error,omitempty"`
}

func (c *Console) Status() ConsoleStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ConsoleStatus{Connected: c.connected, Error: c.lastErr}
}

// Run keeps the session alive until ctx ends, reconnecting with backoff.
func (c *Console) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := c.session(ctx)
		c.mu.Lock()
		c.connected = false
		c.stdin = nil
		if err != nil {
			c.lastErr = err.Error()
		}
		c.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		c.log.Warn("console disconnected", "err", err)
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (c *Console) session(ctx context.Context) error {
	password, err := c.cfg.consolePassword()
	if err != nil {
		return fmt.Errorf("console password: %w", err)
	}
	conf := &ssh.ClientConfig{
		User:            "minecraft-console",
		Auth:            []ssh.AuthMethod{ssh.Password(password)},
		HostKeyCallback: c.checkHostKey,
		Timeout:         10 * time.Second,
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", c.cfg.Console)
	if err != nil {
		return err
	}
	sc, chans, reqs, err := ssh.NewClientConn(conn, c.cfg.Console, conf)
	if err != nil {
		conn.Close()
		return err
	}
	client := ssh.NewClient(sc, chans, reqs)
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	stdin, err := sess.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		return err
	}
	if err := sess.Shell(); err != nil {
		return err
	}

	c.mu.Lock()
	c.stdin = stdin
	c.connected = true
	c.lastErr = ""
	c.mu.Unlock()
	c.log.Info("console connected", "addr", c.cfg.Console)

	done := make(chan error, 3)
	go func() { done <- c.readLines(stdout) }()
	go func() { done <- c.readLines(stderr) }()
	// Keepalive: detect a dead TCP connection (server pod restarted).
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				if _, _, err := client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
					done <- fmt.Errorf("keepalive: %w", err)
					return
				}
			case <-ctx.Done():
				done <- ctx.Err()
				return
			}
		}
	}()
	err = <-done
	if err == nil {
		err = errors.New("console closed the session")
	}
	return err
}

func (c *Console) checkHostKey(_ string, _ net.Addr, key ssh.PublicKey) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hostKey == nil {
		c.hostKey = key
		c.log.Info("trusting console host key", "fingerprint", ssh.FingerprintSHA256(key))
		return nil
	}
	if !bytes.Equal(c.hostKey.Marshal(), key.Marshal()) {
		return fmt.Errorf("console host key changed (now %s); restart this app to trust the new key", ssh.FingerprintSHA256(key))
	}
	return nil
}

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func cleanLine(s string) string {
	s = ansiEscape.ReplaceAllString(s, "")
	s = strings.TrimRight(s, "\r\n")
	// x/term redraws the input line with carriage returns; keep the last part.
	if i := strings.LastIndexByte(s, '\r'); i >= 0 {
		s = s[i+1:]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' {
			return -1
		}
		return r
	}, s)
}

func (c *Console) readLines(r interface{ Read([]byte) (int, error) }) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 256*1024)
	for sc.Scan() {
		line := cleanLine(sc.Text())
		if line == "" {
			continue
		}
		c.publish(line)
	}
	return sc.Err()
}

func (c *Console) publish(line string) {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	c.history = append(c.history, line)
	if len(c.history) > logBufferLines {
		c.history = c.history[len(c.history)-logBufferLines:]
	}
	for ch := range c.subs {
		select {
		case ch <- line:
		default: // slow subscriber: drop rather than block the console
		}
	}
}

// Subscribe returns recent lines and a channel of new ones.
func (c *Console) Subscribe() ([]string, chan string, func()) {
	ch := make(chan string, 256)
	c.subMu.Lock()
	recent := append([]string(nil), c.history...)
	c.subs[ch] = struct{}{}
	c.subMu.Unlock()
	return recent, ch, func() {
		c.subMu.Lock()
		delete(c.subs, ch)
		c.subMu.Unlock()
	}
}

var errNotConnected = errors.New("not connected to the server console")

// Exec sends one command line and collects the output that follows it. The
// console has no request IDs, so the reply is "whatever the server printed
// until it went quiet"; unrelated lines printed at the same moment (a player
// joining, a backup) can be included.
func (c *Console) Exec(ctx context.Context, command string) ([]string, error) {
	c.runMu.Lock()
	defer c.runMu.Unlock()

	_, ch, unsub := c.Subscribe()
	defer unsub()

	c.mu.Lock()
	stdin := c.stdin
	c.mu.Unlock()
	if stdin == nil {
		return nil, errNotConnected
	}
	if _, err := stdin.Write([]byte(command + "\n")); err != nil {
		return nil, fmt.Errorf("send: %w", err)
	}

	var out []string
	deadline := time.NewTimer(maxReplyWait)
	defer deadline.Stop()
	wait := time.NewTimer(firstLineWait)
	defer wait.Stop()
	echoSkipped := false
	for {
		select {
		case line := <-ch:
			// The console echoes what we typed; drop the first echo.
			if !echoSkipped && strings.TrimSpace(line) == command {
				echoSkipped = true
				continue
			}
			if len(out) < maxReplyLines {
				out = append(out, line)
			}
			if !wait.Stop() {
				select {
				case <-wait.C:
				default:
				}
			}
			wait.Reset(quietWait)
		case <-wait.C:
			return out, nil
		case <-deadline.C:
			return out, nil
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
}
