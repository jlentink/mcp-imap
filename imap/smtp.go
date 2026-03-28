package imap

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"
)

// SendOptions holds all options for sending an email.
type SendOptions struct {
	Account   string
	From      string // if empty, uses IMAP username
	To        []string
	CC        []string
	BCC       []string
	Subject   string
	BodyText  string
	BodyHTML  string
	InReplyTo string // Message-ID of original for replies
	References string // References header for threads
}

// SendEmail sends an email using the SMTP configuration for the given account.
func (m *Manager) SendEmail(opts SendOptions) error {
	acc, err := m.cfg.GetAccount(opts.Account)
	if err != nil {
		return err
	}

	smtpCfg := acc.SMTP
	from := opts.From
	if from == "" {
		from = acc.IMAP.Username
	}

	// Build the list of recipients (To + CC + BCC).
	var allRcpt []string
	allRcpt = append(allRcpt, opts.To...)
	allRcpt = append(allRcpt, opts.CC...)
	allRcpt = append(allRcpt, opts.BCC...)

	if len(allRcpt) == 0 {
		return fmt.Errorf("no recipients specified")
	}

	// Build the MIME message.
	msgBytes, err := buildMessage(from, opts)
	if err != nil {
		return fmt.Errorf("building message: %w", err)
	}

	addr := net.JoinHostPort(smtpCfg.Host, fmt.Sprintf("%d", smtpCfg.Port))
	auth := smtp.PlainAuth("", smtpCfg.Username, smtpCfg.Password, smtpCfg.Host)

	if smtpCfg.TLS {
		// Implicit TLS (port 465).
		tlsCfg := &tls.Config{ServerName: smtpCfg.Host}
		conn, err := tls.Dial("tcp", addr, tlsCfg)
		if err != nil {
			return fmt.Errorf("dialing SMTP TLS: %w", err)
		}
		defer conn.Close()

		client, err := smtp.NewClient(conn, smtpCfg.Host)
		if err != nil {
			return fmt.Errorf("creating SMTP client: %w", err)
		}
		defer client.Close()

		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("SMTP auth: %w", err)
		}
		return sendViaClient(client, from, allRcpt, msgBytes)

	} else if smtpCfg.StartTLS {
		// STARTTLS (port 587).
		conn, err := net.DialTimeout("tcp", addr, 30*time.Second)
		if err != nil {
			return fmt.Errorf("dialing SMTP: %w", err)
		}

		client, err := smtp.NewClient(conn, smtpCfg.Host)
		if err != nil {
			return fmt.Errorf("creating SMTP client: %w", err)
		}
		defer client.Close()

		tlsCfg := &tls.Config{ServerName: smtpCfg.Host}
		if err := client.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("STARTTLS: %w", err)
		}

		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("SMTP auth: %w", err)
		}
		return sendViaClient(client, from, allRcpt, msgBytes)

	} else {
		// Plain SMTP (no TLS).
		return smtp.SendMail(addr, auth, from, allRcpt, msgBytes)
	}
}

func sendViaClient(client *smtp.Client, from string, rcpt []string, msg []byte) error {
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("MAIL FROM: %w", err)
	}
	for _, r := range rcpt {
		if err := client.Rcpt(r); err != nil {
			return fmt.Errorf("RCPT TO %s: %w", r, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("writing message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("closing DATA writer: %w", err)
	}
	return client.Quit()
}

// buildMessage constructs a MIME email message.
func buildMessage(from string, opts SendOptions) ([]byte, error) {
	var buf bytes.Buffer

	// Write standard headers.
	fmt.Fprintf(&buf, "From: %s\r\n", from)
	if len(opts.To) > 0 {
		fmt.Fprintf(&buf, "To: %s\r\n", strings.Join(opts.To, ", "))
	}
	if len(opts.CC) > 0 {
		fmt.Fprintf(&buf, "Cc: %s\r\n", strings.Join(opts.CC, ", "))
	}
	fmt.Fprintf(&buf, "Subject: %s\r\n", opts.Subject)
	fmt.Fprintf(&buf, "Date: %s\r\n", time.Now().Format("Mon, 02 Jan 2006 15:04:05 -0700"))
	fmt.Fprintf(&buf, "MIME-Version: 1.0\r\n")

	if opts.InReplyTo != "" {
		fmt.Fprintf(&buf, "In-Reply-To: %s\r\n", opts.InReplyTo)
	}
	if opts.References != "" {
		fmt.Fprintf(&buf, "References: %s\r\n", opts.References)
	}

	hasText := opts.BodyText != ""
	hasHTML := opts.BodyHTML != ""

	switch {
	case hasText && hasHTML:
		// multipart/alternative
		mw := multipart.NewWriter(&buf)
		fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", mw.Boundary())

		// The buf already has headers; we need to write parts after the blank line.
		// Reset and rebuild properly.
		buf.Reset()
		fmt.Fprintf(&buf, "From: %s\r\n", from)
		if len(opts.To) > 0 {
			fmt.Fprintf(&buf, "To: %s\r\n", strings.Join(opts.To, ", "))
		}
		if len(opts.CC) > 0 {
			fmt.Fprintf(&buf, "Cc: %s\r\n", strings.Join(opts.CC, ", "))
		}
		fmt.Fprintf(&buf, "Subject: %s\r\n", opts.Subject)
		fmt.Fprintf(&buf, "Date: %s\r\n", time.Now().Format("Mon, 02 Jan 2006 15:04:05 -0700"))
		fmt.Fprintf(&buf, "MIME-Version: 1.0\r\n")
		if opts.InReplyTo != "" {
			fmt.Fprintf(&buf, "In-Reply-To: %s\r\n", opts.InReplyTo)
		}
		if opts.References != "" {
			fmt.Fprintf(&buf, "References: %s\r\n", opts.References)
		}

		mw = multipart.NewWriter(&buf)
		fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", mw.Boundary())

		// text/plain part
		th := textproto.MIMEHeader{}
		th.Set("Content-Type", "text/plain; charset=UTF-8")
		th.Set("Content-Transfer-Encoding", "quoted-printable")
		tw, err := mw.CreatePart(th)
		if err != nil {
			return nil, err
		}
		qw := quotedprintable.NewWriter(tw)
		if _, err := qw.Write([]byte(opts.BodyText)); err != nil {
			return nil, err
		}
		qw.Close()

		// text/html part
		hh := textproto.MIMEHeader{}
		hh.Set("Content-Type", "text/html; charset=UTF-8")
		hh.Set("Content-Transfer-Encoding", "quoted-printable")
		hw, err := mw.CreatePart(hh)
		if err != nil {
			return nil, err
		}
		qwh := quotedprintable.NewWriter(hw)
		if _, err := qwh.Write([]byte(opts.BodyHTML)); err != nil {
			return nil, err
		}
		qwh.Close()

		if err := mw.Close(); err != nil {
			return nil, err
		}

	case hasHTML:
		fmt.Fprintf(&buf, "Content-Type: text/html; charset=UTF-8\r\n")
		fmt.Fprintf(&buf, "Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		qw := quotedprintable.NewWriter(&buf)
		if _, err := qw.Write([]byte(opts.BodyHTML)); err != nil {
			return nil, err
		}
		qw.Close()

	default:
		fmt.Fprintf(&buf, "Content-Type: text/plain; charset=UTF-8\r\n")
		fmt.Fprintf(&buf, "Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		qw := quotedprintable.NewWriter(&buf)
		body := opts.BodyText
		if body == "" {
			body = ""
		}
		if _, err := qw.Write([]byte(body)); err != nil {
			return nil, err
		}
		qw.Close()
	}

	return buf.Bytes(), nil
}
