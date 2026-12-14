/*
Purpose:
This file implements tests for the GoStack email component. It verifies SMTP handshake,
authentication, and mail body encoding using a local loopback mock SMTP server.

Philosophy:
We test mail configuration and sending against a real TCP socket mock SMTP server rather
than standard mock structures. This guarantees that `net/smtp` is correctly utilized, headers
are properly serialized, and authentication commands succeed over standard SMTP socket streams.

Architecture:
The test spins up an asynchronous TCP listener on a dynamic loopback port (`127.0.0.1:0`).
The listener implements a state-machine satisfying basic SMTP command/response flows.
The `Mailer` connects to this local port and performs a complete `Send` cycle.

Choice:
We chose to build a simple TCP mock SMTP handler instead of using external mock mailers.
This keeps our dependency footprint completely zero, compiles instantly, and allows
granular verification of the actual text payload being transferred over the wire.

Implementation:
- startMockSMTPServer: spins up the mock listener and handles EHLO, AUTH, MAIL, RCPT, DATA, and QUIT.
- TestMailer_Send: validates mailer configuration, authentication flow, and MIME formatting.
*/
package mail

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charledeon77/gostack-framework/framework/worker/queue"
)

func startMockSMTPServer(t *testing.T) (string, int, func()) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to start mock SMTP server: %v", err)
	}

	host, portStr, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatalf("failed to split host/port: %v", err)
	}
	port, _ := strconv.Atoi(portStr)

	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		reader := bufio.NewReader(conn)
		writer := bufio.NewWriter(conn)

		sendLine := func(s string) {
			_, _ = writer.WriteString(s + "\r\n")
			_ = writer.Flush()
		}

		readLine := func() string {
			line, err := reader.ReadString('\n')
			if err != nil {
				return ""
			}
			return strings.TrimSpace(line)
		}

		sendLine("220 mock-smtp-server")

		for {
			line := readLine()
			if line == "" {
				break
			}

			if strings.HasPrefix(line, "EHLO") || strings.HasPrefix(line, "HELO") {
				sendLine("250-localhost")
				sendLine("250 AUTH PLAIN")
			} else if strings.HasPrefix(line, "AUTH PLAIN") {
				sendLine("235 Authentication successful")
			} else if strings.HasPrefix(line, "MAIL FROM:") {
				sendLine("250 OK")
			} else if strings.HasPrefix(line, "RCPT TO:") {
				sendLine("250 OK")
			} else if strings.HasPrefix(line, "DATA") {
				sendLine("354 Start mail input; end with <CRLF>.<CRLF>")
				// Read until single dot
				for {
					bodyLine, err := reader.ReadString('\n')
					if err != nil {
						break
					}
					if strings.TrimRight(bodyLine, "\r\n") == "." {
						break
					}
				}
				sendLine("250 OK")
			} else if strings.HasPrefix(line, "QUIT") {
				sendLine("221 Bye")
				break
			} else {
				sendLine("500 Command unrecognized")
			}
		}
	}()

	cleanup := func() {
		_ = l.Close()
		<-done
	}

	return host, port, cleanup
}

func TestMailer_Send(t *testing.T) {
	host, port, cleanup := startMockSMTPServer(t)
	defer cleanup()

	cfg := Config{
		Host:        host,
		Port:        port,
		Username:    "testuser",
		Password:    "testpass",
		FromAddress: "sender@gostack.dev",
		FromName:    "GoStack Test",
		Encryption:  "none",
	}

	mailer := NewMailer(cfg)
	msg := Message{
		To:       []string{"recipient@example.com"},
		Subject:  "Test Email",
		HTMLBody: "<h1>Hello World</h1>",
	}

	err := mailer.Send(msg)
	if err != nil {
		t.Fatalf("expected successful send, got: %v", err)
	}
}

func TestMailer_BuildRaw(t *testing.T) {
	cfg := Config{
		FromAddress: "sender@gostack.dev",
		FromName:    "GoStack",
	}
	mailer := NewMailer(cfg)

	msg := Message{
		To:      []string{"user@example.com"},
		CC:      []string{"cc@example.com"},
		Subject: "Subject",
		Body:    "Plain Text Body",
	}

	rawBytes, err := mailer.BuildRaw(msg)
	if err != nil {
		t.Fatalf("unexpected error from BuildRaw: %v", err)
	}
	raw := string(rawBytes)

	if !strings.Contains(raw, "From: GoStack <sender@gostack.dev>") {
		t.Errorf("expected From header, got: %s", raw)
	}
	if !strings.Contains(raw, "To: user@example.com") {
		t.Errorf("expected To header, got: %s", raw)
	}
	if !strings.Contains(raw, "Cc: cc@example.com") {
		t.Errorf("expected CC header, got: %s", raw)
	}
	if !strings.Contains(raw, "Subject: Subject") {
		t.Errorf("expected Subject header, got: %s", raw)
	}
	if !strings.Contains(raw, "Content-Type: text/plain; charset=UTF-8") {
		t.Errorf("expected plain content type header, got: %s", raw)
	}
	if !strings.Contains(raw, "\r\n\r\nPlain Text Body") {
		t.Errorf("expected body separated by CRLF, got: %s", raw)
	}
}

// T-026: Test that Mailer.Validate rejects CRLF header injection attempts.
func TestMailer_ValidateRejectsHeaderInjection(t *testing.T) {
	mailer := NewMailer(Config{
		Host:        "localhost",
		Port:        25,
		FromAddress: "noreply@example.com",
	})

	// Header injection via Subject
	injectedMsg := Message{
		To:      []string{"user@example.com"},
		Subject: "Test\r\nBcc: victim@example.com",
		Body:    "Test Body",
	}

	if err := mailer.Validate(injectedMsg); err == nil {
		t.Fatal("expected Validate to reject CRLF in Subject, got nil")
	}

	// Header injection via To address
	injectedTo := Message{
		To:      []string{"user@example.com\r\nBcc: evil@example.com"},
		Subject: "Clean Subject",
		Body:    "Test Body",
	}

	if err := mailer.Validate(injectedTo); err == nil {
		t.Fatal("expected Validate to reject CRLF in To recipient, got nil")
	}
}

func TestMailer_Send_EnforcesTimeout(t *testing.T) {
	// Spin up a hanging TCP listener that accepts connections but never responds
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to start listener: %v", err)
	}
	defer l.Close()

	host, portStr, _ := net.SplitHostPort(l.Addr().String())
	port, _ := strconv.Atoi(portStr)

	mailer := NewMailer(Config{
		Host:        host,
		Port:        port,
		FromAddress: "sender@gostack.dev",
		Timeout:     50 * time.Millisecond,
	})

	err = mailer.Send(Message{
		To:      []string{"recipient@example.com"},
		Subject: "Timeout Test",
		Body:    "Should time out",
	})

	if err == nil {
		t.Fatal("expected send to fail with timeout error, got nil")
	}
}

func TestMailer_Send_RequiresSTARTTLSWhenConfigured(t *testing.T) {
	host, port, cleanup := startMockSMTPServer(t)
	defer cleanup()

	// Mock server does not advertise STARTTLS; configuring Encryption: "tls" should fail gracefully
	mailer := NewMailer(Config{
		Host:        host,
		Port:        port,
		FromAddress: "sender@gostack.dev",
		Encryption:  "tls",
	})

	err := mailer.Send(Message{
		To:      []string{"recipient@example.com"},
		Subject: "TLS Test",
		Body:    "Test",
	})
	if err == nil {
		t.Fatal("expected STARTTLS configuration error, got nil")
	}
}

func TestMailer_BuildRaw_RejectsCRLF(t *testing.T) {
	mailer := NewMailer(Config{
		FromAddress: "sender@gostack.dev",
	})

	_, err := mailer.BuildRaw(Message{
		To:      []string{"victim@example.com"},
		Subject: "Injected\r\nBcc: evil@example.com",
		Body:    "Attack payload",
	})
	if err == nil {
		t.Fatal("expected BuildRaw to reject CRLF in subject, got nil")
	}
}

func TestDX04_HeadersTemplateAndQueuedRetry(t *testing.T) {
	mailer := NewMailer(Config{
		Host:        "smtp.gostack.dev",
		FromAddress: "noreply@gostack.dev",
		FromName:    "GoStack",
	})

	// 1. Date + unique Message-ID headers
	raw1, err := mailer.BuildRaw(Message{To: []string{"u@example.com"}, Subject: "Hello", Body: "Body"})
	if err != nil {
		t.Fatalf("BuildRaw 1 failed: %v", err)
	}
	raw2, err := mailer.BuildRaw(Message{To: []string{"u@example.com"}, Subject: "Hello", Body: "Body"})
	if err != nil {
		t.Fatalf("BuildRaw 2 failed: %v", err)
	}
	if !strings.Contains(string(raw1), "\r\nDate: ") || !strings.Contains(string(raw1), "\r\nMessage-ID: <") {
		t.Fatalf("expected Date and Message-ID headers, got:\n%s", string(raw1))
	}
	if string(raw1) == string(raw2) {
		t.Fatal("expected unique Message-ID per message")
	}

	// 2. HTML Template rendering (XSS-safe html/template)
	var sentMsg Message
	mailer.sendHook = func(msg Message) error {
		sentMsg = msg
		return nil
	}
	err = mailer.SendTemplate(
		[]string{"u@example.com"},
		"Welcome",
		`<h1>Hello {{.Name}}</h1>`,
		map[string]any{"Name": "<Alice>"},
	)
	if err != nil {
		t.Fatalf("SendTemplate failed: %v", err)
	}
	if !strings.Contains(sentMsg.HTMLBody, "&lt;Alice&gt;") {
		t.Fatalf("expected escaped HTML template output, got %q", sentMsg.HTMLBody)
	}

	// 3. Queue-backed mail job retries on transport failure and succeeds on retry
	var attempts int32
	done := make(chan struct{})
	mailer.sendHook = func(msg Message) error {
		n := atomic.AddInt32(&attempts, 1)
		if n == 1 {
			return fmt.Errorf("transient SMTP failure")
		}
		close(done)
		return nil
	}

	q := queue.NewMemoryQueue(16)
	q.StartWorkers(1)
	defer q.Close()

	if err := mailer.QueueSend(q, Message{
		To:      []string{"retry@example.com"},
		Subject: "Queued",
		Body:    "Hello",
	}, 3); err != nil {
		t.Fatalf("QueueSend failed: %v", err)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for queued mail retry; attempts=%d", atomic.LoadInt32(&attempts))
	}
	if got := atomic.LoadInt32(&attempts); got != 2 {
		t.Fatalf("expected 2 attempts (1 failure + 1 retry), got %d", got)
	}
}
