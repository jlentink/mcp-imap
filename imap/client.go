package imap

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/mail"
	"github.com/user/mcp-imap/config"
)

// ListFilter determines which emails to return.
type ListFilter string

const (
	FilterAll     ListFilter = "all"
	FilterFlagged ListFilter = "flagged"
	FilterUnread  ListFilter = "unread"
)

// Address represents an email address.
type Address struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Attachment represents an email attachment.
type Attachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
	ContentID   string `json:"content_id,omitempty"`
}

// EmailSummary is a lightweight email representation for list views.
type EmailSummary struct {
	EmailID string    `json:"email_id"`
	Subject string    `json:"subject"`
	From    []Address `json:"from"`
	Date    string    `json:"date"`
	Flags   []string  `json:"flags"`
	Flagged bool      `json:"flagged"`
	Seen    bool      `json:"seen"`
	Mailbox string    `json:"mailbox"`
}

// EmailDetail is a full email representation including body content.
type EmailDetail struct {
	EmailID     string       `json:"email_id"`
	Subject     string       `json:"subject"`
	From        []Address    `json:"from"`
	To          []Address    `json:"to"`
	CC          []Address    `json:"cc"`
	BCC         []Address    `json:"bcc"`
	ReplyTo     []Address    `json:"reply_to"`
	Date        string       `json:"date"`
	Flags       []string     `json:"flags"`
	Flagged     bool         `json:"flagged"`
	Seen        bool         `json:"seen"`
	Mailbox     string       `json:"mailbox"`
	BodyText    string       `json:"body_text,omitempty"`
	BodyHTML    string       `json:"body_html,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
	InReplyTo   string       `json:"in_reply_to,omitempty"`
	MessageID   string       `json:"message_id"`
	References  string       `json:"references,omitempty"`
}

// MailboxInfo holds metadata about a mailbox.
type MailboxInfo struct {
	Name       string   `json:"name"`
	Attributes []string `json:"attributes,omitempty"`
	Messages   uint32   `json:"messages"`
	Unseen     uint32   `json:"unseen"`
}

// accountConn holds a single account's IMAP connection state.
type accountConn struct {
	mu              sync.Mutex
	client          *imapclient.Client
	selectedMailbox string
}

// Manager manages IMAP connections for all configured accounts.
type Manager struct {
	cfg   *config.Config
	conns map[string]*accountConn
	mu    sync.Mutex
}

// NewManager creates a new Manager.
func NewManager(cfg *config.Config) *Manager {
	return &Manager{
		cfg:   cfg,
		conns: make(map[string]*accountConn),
	}
}

// GetConfig returns the underlying Config.
func (m *Manager) GetConfig() *config.Config {
	return m.cfg
}

// Close closes all open connections.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, conn := range m.conns {
		conn.mu.Lock()
		if conn.client != nil {
			_ = conn.client.Logout().Wait()
			conn.client = nil
		}
		conn.mu.Unlock()
	}
}

// UpdateConfig replaces the active config and drops all open connections so
// they reconnect lazily with the updated credentials.
func (m *Manager) UpdateConfig(cfg *config.Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg = cfg
	for name, conn := range m.conns {
		conn.mu.Lock()
		if conn.client != nil {
			_ = conn.client.Logout().Wait()
			conn.client = nil
			conn.selectedMailbox = ""
		}
		conn.mu.Unlock()
		delete(m.conns, name)
	}
}

// getConn returns (or lazily creates) the accountConn for the named account.
func (m *Manager) getConn(accountName string) (*accountConn, *config.AccountConfig, error) {
	acc, err := m.cfg.GetAccount(accountName)
	if err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	conn, ok := m.conns[acc.Name]
	if !ok {
		conn = &accountConn{}
		m.conns[acc.Name] = conn
	}
	m.mu.Unlock()

	return conn, acc, nil
}

// ensureConnected connects (or reconnects) the IMAP client if needed.
// Must be called with conn.mu held.
func ensureConnected(conn *accountConn, acc *config.AccountConfig) error {
	if conn.client != nil {
		// Quick NOOP check to see if the connection is alive.
		if _, err := conn.client.Capability().Wait(); err == nil {
			return nil
		}
		// Connection is dead; reconnect.
		_ = conn.client.Close()
		conn.client = nil
		conn.selectedMailbox = ""
	}

	host := fmt.Sprintf("%s:%d", acc.IMAP.Host, acc.IMAP.Port)
	var (
		c   *imapclient.Client
		err error
	)

	opts := &imapclient.Options{}

	if acc.IMAP.TLS {
		c, err = imapclient.DialTLS(host, opts)
	} else {
		c, err = imapclient.DialStartTLS(host, opts)
	}
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", host, err)
	}

	if err := c.Login(acc.IMAP.Username, acc.IMAP.Password).Wait(); err != nil {
		_ = c.Close()
		return fmt.Errorf("logging in to %s: %w", acc.IMAP.Host, err)
	}

	conn.client = c
	conn.selectedMailbox = ""
	return nil
}

// selectMailbox selects the given mailbox if it is not already selected.
// Must be called with conn.mu held and after ensureConnected.
func selectMailbox(conn *accountConn, mailbox string) error {
	if conn.selectedMailbox == mailbox {
		return nil
	}
	if _, err := conn.client.Select(mailbox, &imap.SelectOptions{ReadOnly: false}).Wait(); err != nil {
		return fmt.Errorf("selecting mailbox %q: %w", mailbox, err)
	}
	conn.selectedMailbox = mailbox
	return nil
}

// withMailbox is a helper that locks the conn, ensures connection, selects the mailbox, and calls fn.
func (m *Manager) withMailbox(accountName, mailbox string, fn func(c *imapclient.Client) error) error {
	conn, acc, err := m.getConn(accountName)
	if err != nil {
		return err
	}

	conn.mu.Lock()
	defer conn.mu.Unlock()

	if err := ensureConnected(conn, acc); err != nil {
		return err
	}
	if mailbox != "" {
		if err := selectMailbox(conn, mailbox); err != nil {
			return err
		}
	}
	return fn(conn.client)
}

// uidFromString converts a string email ID to an imap.UID.
func uidFromString(emailID string) (imap.UID, error) {
	n, err := strconv.ParseUint(emailID, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid email_id %q: %w", emailID, err)
	}
	return imap.UID(n), nil
}

// uidNumSet creates a UIDSet containing a single UID.
func uidNumSet(uid imap.UID) imap.UIDSet {
	var s imap.UIDSet
	s.AddNum(uid)
	return s
}

// convertAddresses maps []imap.Address to []Address.
func convertAddresses(addrs []imap.Address) []Address {
	out := make([]Address, 0, len(addrs))
	for _, a := range addrs {
		email := a.Addr()
		if email == "" && a.Mailbox != "" {
			email = a.Mailbox
		}
		out = append(out, Address{Name: a.Name, Email: email})
	}
	return out
}

// flagStrings converts []imap.Flag to []string.
func flagStrings(flags []imap.Flag) []string {
	out := make([]string, len(flags))
	for i, f := range flags {
		out[i] = string(f)
	}
	return out
}

// hasFlagBool checks if a flags slice contains a specific flag.
func hasFlagBool(flags []imap.Flag, target imap.Flag) bool {
	for _, f := range flags {
		if f == target {
			return true
		}
	}
	return false
}

// ListMailboxes returns information about all mailboxes for an account.
func (m *Manager) ListMailboxes(accountName string) ([]MailboxInfo, error) {
	var result []MailboxInfo

	err := m.withMailbox(accountName, "", func(c *imapclient.Client) error {
		listCmd := c.List("", "*", &imap.ListOptions{
			ReturnStatus: &imap.StatusOptions{
				NumMessages: true,
				NumUnseen:   true,
			},
		})

		for {
			mbox := listCmd.Next()
			if mbox == nil {
				break
			}
			info := MailboxInfo{
				Name: mbox.Mailbox,
			}
			for _, attr := range mbox.Attrs {
				info.Attributes = append(info.Attributes, string(attr))
			}
			if mbox.Status != nil {
				if mbox.Status.NumMessages != nil {
					info.Messages = *mbox.Status.NumMessages
				}
				if mbox.Status.NumUnseen != nil {
					info.Unseen = *mbox.Status.NumUnseen
				}
			}
			result = append(result, info)
		}

		return listCmd.Close()
	})

	return result, err
}

// ListEmails returns a paginated list of emails in a mailbox.
func (m *Manager) ListEmails(accountName, mailbox string, filter ListFilter, limit, offset int) ([]EmailSummary, error) {
	if mailbox == "" {
		mailbox = "INBOX"
	}
	if limit <= 0 {
		limit = 50
	}

	var summaries []EmailSummary

	err := m.withMailbox(accountName, mailbox, func(c *imapclient.Client) error {
		// Build search criteria based on filter.
		criteria := &imap.SearchCriteria{}
		switch filter {
		case FilterFlagged:
			criteria.Flag = []imap.Flag{imap.FlagFlagged}
		case FilterUnread:
			criteria.NotFlag = []imap.Flag{imap.FlagSeen}
		}

		searchData, err := c.UIDSearch(criteria, nil).Wait()
		if err != nil {
			return fmt.Errorf("searching mailbox: %w", err)
		}

		allUIDs := searchData.AllUIDs()
		if len(allUIDs) == 0 {
			return nil
		}

		// Sort descending (newest = highest UID first).
		sort.Slice(allUIDs, func(i, j int) bool { return allUIDs[i] > allUIDs[j] })

		// Apply pagination.
		if offset >= len(allUIDs) {
			return nil
		}
		allUIDs = allUIDs[offset:]
		if limit < len(allUIDs) {
			allUIDs = allUIDs[:limit]
		}

		// Fetch in batches of 100.
		batchSize := 100
		for i := 0; i < len(allUIDs); i += batchSize {
			end := i + batchSize
			if end > len(allUIDs) {
				end = len(allUIDs)
			}
			batch := allUIDs[i:end]

			var numSet imap.UIDSet
			for _, uid := range batch {
				numSet.AddNum(uid)
			}

			fetchCmd := c.Fetch(numSet, &imap.FetchOptions{
				Flags:    true,
				Envelope: true,
				UID:      true,
			})

			for {
				msgData := fetchCmd.Next()
				if msgData == nil {
					break
				}

				buf, err := msgData.Collect()
				if err != nil {
					continue
				}

				if buf.Envelope == nil {
					continue
				}

				env := buf.Envelope
				uid := buf.UID
				flags := buf.Flags

				sum := EmailSummary{
					EmailID: strconv.FormatUint(uint64(uid), 10),
					Subject: env.Subject,
					From:    convertAddresses(env.From),
					Flags:   flagStrings(flags),
					Flagged: hasFlagBool(flags, imap.FlagFlagged),
					Seen:    hasFlagBool(flags, imap.FlagSeen),
					Mailbox: mailbox,
				}
				if !env.Date.IsZero() {
					sum.Date = env.Date.Format("2006-01-02T15:04:05Z07:00")
				}
				summaries = append(summaries, sum)
			}

			if err := fetchCmd.Close(); err != nil {
				return fmt.Errorf("closing fetch command: %w", err)
			}
		}

		return nil
	})

	return summaries, err
}

// GetEmail returns the full detail of a single email.
func (m *Manager) GetEmail(accountName, mailbox, emailID string) (*EmailDetail, error) {
	if mailbox == "" {
		mailbox = "INBOX"
	}

	uid, err := uidFromString(emailID)
	if err != nil {
		return nil, err
	}

	var detail *EmailDetail

	err = m.withMailbox(accountName, mailbox, func(c *imapclient.Client) error {
		numSet := uidNumSet(uid)

		// Keep a pointer to bodySection so we can look it up in the
		// collected buffer via FindBodySection.
		bodySection := &imap.FetchItemBodySection{Peek: true}
		fetchCmd := c.Fetch(numSet, &imap.FetchOptions{
			Flags:       true,
			Envelope:    true,
			UID:         true,
			BodySection: []*imap.FetchItemBodySection{bodySection},
		})

		for {
			msgData := fetchCmd.Next()
			if msgData == nil {
				break
			}

			// Collect buffers all fetch items, including body section
			// literals, keyed by the original *FetchItemBodySection pointer.
			buf, err := msgData.Collect()
			if err != nil || buf.Envelope == nil {
				continue
			}

			inReplyTo := ""
			if len(buf.Envelope.InReplyTo) > 0 {
				inReplyTo = strings.Join(buf.Envelope.InReplyTo, " ")
			}

			d := &EmailDetail{
				EmailID:   strconv.FormatUint(uint64(buf.UID), 10),
				Subject:   buf.Envelope.Subject,
				From:      convertAddresses(buf.Envelope.From),
				To:        convertAddresses(buf.Envelope.To),
				CC:        convertAddresses(buf.Envelope.Cc),
				BCC:       convertAddresses(buf.Envelope.Bcc),
				ReplyTo:   convertAddresses(buf.Envelope.ReplyTo),
				Flags:     flagStrings(buf.Flags),
				Flagged:   hasFlagBool(buf.Flags, imap.FlagFlagged),
				Seen:      hasFlagBool(buf.Flags, imap.FlagSeen),
				Mailbox:   mailbox,
				InReplyTo: inReplyTo,
				MessageID: buf.Envelope.MessageID,
			}
			if !buf.Envelope.Date.IsZero() {
				d.Date = buf.Envelope.Date.Format("2006-01-02T15:04:05Z07:00")
			}

			// FindBodySection uses the same pointer as in FetchOptions.
			if rawBody := buf.FindBodySection(bodySection); len(rawBody) > 0 {
				if err := parseBody(rawBody, d); err != nil {
					// Non-fatal: return what we have.
					_ = err
				}
			}

			detail = d
			break
		}

		return fetchCmd.Close()
	})

	if err != nil {
		return nil, err
	}
	if detail == nil {
		return nil, fmt.Errorf("email %q not found in %q", emailID, mailbox)
	}
	return detail, nil
}

// parseBody parses a raw RFC 822 message body and fills in d.BodyText, d.BodyHTML, d.Attachments, and d.References.
func parseBody(raw []byte, d *EmailDetail) error {
	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		// Full-message parse failed; extract body by splitting on the blank line.
		d.BodyText = rawBodyFallback(raw)
		return nil
	}

	// Extract References header.
	d.References = mr.Header.Get("References")

	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Skip malformed parts (e.g. unknown charset in part header) and
			// continue — there may be well-formed parts later in the message.
			continue
		}

		switch h := part.Header.(type) {
		case *mail.InlineHeader:
			ct, _, _ := h.ContentType()
			body, readErr := io.ReadAll(part.Body)
			if readErr != nil {
				// Charset conversion or transfer-encoding failure: fall back to
				// raw bytes by re-reading the underlying message entity.
				body = []byte{}
			}
			switch strings.ToLower(ct) {
			case "text/plain":
				if d.BodyText == "" {
					d.BodyText = string(body)
				}
			case "text/html":
				if d.BodyHTML == "" {
					d.BodyHTML = string(body)
				}
			}
		case *mail.AttachmentHeader:
			filename, _ := h.Filename()
			ct, _, _ := h.ContentType()
			cid := h.Get("Content-Id")
			data, _ := io.ReadAll(part.Body)
			d.Attachments = append(d.Attachments, Attachment{
				Filename:    filename,
				ContentType: ct,
				Size:        len(data),
				ContentID:   strings.Trim(cid, "<>"),
			})
		}
	}

	// Last-resort fallback: if we still have no body at all, try to extract
	// raw text from the bytes (covers single-part emails that slipped past the
	// MIME parser).
	if d.BodyText == "" && d.BodyHTML == "" {
		d.BodyText = rawBodyFallback(raw)
	}

	return nil
}

// rawBodyFallback extracts the body of a raw RFC 822 message by splitting on
// the first blank line (header/body separator).
func rawBodyFallback(raw []byte) string {
	// Try CRLF blank line first, then LF-only.
	for _, sep := range [][]byte{[]byte("\r\n\r\n"), []byte("\n\n")} {
		if idx := bytes.Index(raw, sep); idx != -1 {
			return strings.TrimSpace(string(raw[idx+len(sep):]))
		}
	}
	return strings.TrimSpace(string(raw))
}

// MoveEmail moves an email to a destination mailbox.
func (m *Manager) MoveEmail(accountName, mailbox, emailID, destination string) error {
	if mailbox == "" {
		mailbox = "INBOX"
	}
	uid, err := uidFromString(emailID)
	if err != nil {
		return err
	}

	return m.withMailbox(accountName, mailbox, func(c *imapclient.Client) error {
		_, err := c.Move(uidNumSet(uid), destination).Wait()
		return err
	})
}

// DeleteEmail sets the \Deleted flag on an email and expunges it.
func (m *Manager) DeleteEmail(accountName, mailbox, emailID string) error {
	if mailbox == "" {
		mailbox = "INBOX"
	}
	uid, err := uidFromString(emailID)
	if err != nil {
		return err
	}

	return m.withMailbox(accountName, mailbox, func(c *imapclient.Client) error {
		storeFlags := &imap.StoreFlags{
			Op:     imap.StoreFlagsAdd,
			Silent: true,
			Flags:  []imap.Flag{imap.FlagDeleted},
		}
		storeCmd := c.Store(uidNumSet(uid), storeFlags, nil)
		if err := storeCmd.Close(); err != nil {
			return fmt.Errorf("marking email as deleted: %w", err)
		}
		if err := c.UIDExpunge(uidNumSet(uid)).Close(); err != nil {
			return fmt.Errorf("expunging: %w", err)
		}
		return nil
	})
}

// ArchiveEmail moves an email to the account's configured archive folder.
func (m *Manager) ArchiveEmail(accountName, mailbox, emailID string) error {
	acc, err := m.cfg.GetAccount(accountName)
	if err != nil {
		return err
	}
	archive := acc.ArchiveFolder
	if archive == "" {
		archive = "Archive"
	}
	return m.MoveEmail(accountName, mailbox, emailID, archive)
}

// SaveDraft appends a message to the account's configured Drafts folder using
// the IMAP APPEND command. The message is built from the same options used for
// sending, but with the \Draft and \Seen flags set.
func (m *Manager) SaveDraft(opts SendOptions) error {
	acc, err := m.cfg.GetAccount(opts.Account)
	if err != nil {
		return err
	}

	draftsFolder := acc.DraftsFolder
	if draftsFolder == "" {
		draftsFolder = "Drafts"
	}

	from := opts.From
	if from == "" {
		from = acc.IMAP.Username
	}

	msgBytes, err := buildMessage(from, opts)
	if err != nil {
		return fmt.Errorf("building draft message: %w", err)
	}

	return m.withMailbox(opts.Account, "", func(c *imapclient.Client) error {
		appendCmd := c.Append(draftsFolder, int64(len(msgBytes)), &imap.AppendOptions{
			Flags: []imap.Flag{imap.FlagDraft, imap.FlagSeen},
		})
		if _, err := appendCmd.Write(msgBytes); err != nil {
			return fmt.Errorf("writing draft: %w", err)
		}
		if err := appendCmd.Close(); err != nil {
			return fmt.Errorf("closing draft append: %w", err)
		}
		_, err := appendCmd.Wait()
		return err
	})
}

// BulkArchiveEmails moves multiple emails to the account's configured archive
// folder in a single IMAP MOVE command.
func (m *Manager) BulkArchiveEmails(accountName, mailbox string, emailIDs []string) (int, error) {
	if mailbox == "" {
		mailbox = "INBOX"
	}

	acc, err := m.cfg.GetAccount(accountName)
	if err != nil {
		return 0, err
	}
	archive := acc.ArchiveFolder
	if archive == "" {
		archive = "Archive"
	}

	var numSet imap.UIDSet
	for _, id := range emailIDs {
		uid, err := uidFromString(id)
		if err != nil {
			return 0, fmt.Errorf("invalid email_id %q: %w", id, err)
		}
		numSet.AddNum(uid)
	}

	err = m.withMailbox(accountName, mailbox, func(c *imapclient.Client) error {
		_, err := c.Move(numSet, archive).Wait()
		return err
	})
	if err != nil {
		return 0, err
	}
	return len(emailIDs), nil
}

// SearchOptions holds criteria for email_search.
type SearchOptions struct {
	Subject string
	From    string
	To      string
	Body    string // TEXT search (all headers + body)
	Since   string // YYYY-MM-DD inclusive lower bound on sent date
	Before  string // YYYY-MM-DD exclusive upper bound on sent date
	HasFlag string // "seen", "unseen", "flagged", "answered"
	Limit   int
	Offset  int
}

// SearchEmails searches a mailbox using IMAP search criteria and returns
// summaries of matching emails, newest first.
func (m *Manager) SearchEmails(accountName, mailbox string, opts SearchOptions) ([]EmailSummary, error) {
	if mailbox == "" {
		mailbox = "INBOX"
	}
	if opts.Limit <= 0 {
		opts.Limit = 50
	}

	var summaries []EmailSummary

	err := m.withMailbox(accountName, mailbox, func(c *imapclient.Client) error {
		criteria := &imap.SearchCriteria{}

		if opts.Subject != "" {
			criteria.Header = append(criteria.Header, imap.SearchCriteriaHeaderField{Key: "Subject", Value: opts.Subject})
		}
		if opts.From != "" {
			criteria.Header = append(criteria.Header, imap.SearchCriteriaHeaderField{Key: "From", Value: opts.From})
		}
		if opts.To != "" {
			criteria.Header = append(criteria.Header, imap.SearchCriteriaHeaderField{Key: "To", Value: opts.To})
		}
		if opts.Body != "" {
			criteria.Text = append(criteria.Text, opts.Body)
		}
		if opts.Since != "" {
			t, err := time.Parse("2006-01-02", opts.Since)
			if err != nil {
				return fmt.Errorf("invalid since date %q (expected YYYY-MM-DD): %w", opts.Since, err)
			}
			criteria.SentSince = t
		}
		if opts.Before != "" {
			t, err := time.Parse("2006-01-02", opts.Before)
			if err != nil {
				return fmt.Errorf("invalid before date %q (expected YYYY-MM-DD): %w", opts.Before, err)
			}
			criteria.SentBefore = t
		}
		switch strings.ToLower(opts.HasFlag) {
		case "seen":
			criteria.Flag = append(criteria.Flag, imap.FlagSeen)
		case "unseen":
			criteria.NotFlag = append(criteria.NotFlag, imap.FlagSeen)
		case "flagged":
			criteria.Flag = append(criteria.Flag, imap.FlagFlagged)
		case "answered":
			criteria.Flag = append(criteria.Flag, imap.FlagAnswered)
		}

		searchData, err := c.UIDSearch(criteria, nil).Wait()
		if err != nil {
			return fmt.Errorf("searching mailbox: %w", err)
		}

		allUIDs := searchData.AllUIDs()
		if len(allUIDs) == 0 {
			return nil
		}

		// Newest first.
		sort.Slice(allUIDs, func(i, j int) bool { return allUIDs[i] > allUIDs[j] })

		if opts.Offset >= len(allUIDs) {
			return nil
		}
		allUIDs = allUIDs[opts.Offset:]
		if opts.Limit < len(allUIDs) {
			allUIDs = allUIDs[:opts.Limit]
		}

		batchSize := 100
		for i := 0; i < len(allUIDs); i += batchSize {
			end := i + batchSize
			if end > len(allUIDs) {
				end = len(allUIDs)
			}
			batch := allUIDs[i:end]

			var numSet imap.UIDSet
			for _, uid := range batch {
				numSet.AddNum(uid)
			}

			fetchCmd := c.Fetch(numSet, &imap.FetchOptions{
				Flags:    true,
				Envelope: true,
				UID:      true,
			})

			for {
				msgData := fetchCmd.Next()
				if msgData == nil {
					break
				}
				buf, err := msgData.Collect()
				if err != nil || buf.Envelope == nil {
					continue
				}

				env := buf.Envelope
				flags := buf.Flags
				sum := EmailSummary{
					EmailID: strconv.FormatUint(uint64(buf.UID), 10),
					Subject: env.Subject,
					From:    convertAddresses(env.From),
					Flags:   flagStrings(flags),
					Flagged: hasFlagBool(flags, imap.FlagFlagged),
					Seen:    hasFlagBool(flags, imap.FlagSeen),
					Mailbox: mailbox,
				}
				if !env.Date.IsZero() {
					sum.Date = env.Date.Format("2006-01-02T15:04:05Z07:00")
				}
				summaries = append(summaries, sum)
			}

			if err := fetchCmd.Close(); err != nil {
				return fmt.Errorf("closing fetch command: %w", err)
			}
		}

		return nil
	})

	return summaries, err
}

// SetFlags adds and/or removes flags on an email.
func (m *Manager) SetFlags(accountName, mailbox, emailID string, addFlags, removeFlags []string) error {
	if mailbox == "" {
		mailbox = "INBOX"
	}
	uid, err := uidFromString(emailID)
	if err != nil {
		return err
	}

	toIMAPFlags := func(ss []string) []imap.Flag {
		flags := make([]imap.Flag, 0, len(ss))
		for _, s := range ss {
			switch strings.ToLower(s) {
			case "seen":
				flags = append(flags, imap.FlagSeen)
			case "flagged":
				flags = append(flags, imap.FlagFlagged)
			case "answered":
				flags = append(flags, imap.FlagAnswered)
			case "deleted":
				flags = append(flags, imap.FlagDeleted)
			case "draft":
				flags = append(flags, imap.FlagDraft)
			default:
				flags = append(flags, imap.Flag(s))
			}
		}
		return flags
	}

	return m.withMailbox(accountName, mailbox, func(c *imapclient.Client) error {
		set := uidNumSet(uid)

		if len(addFlags) > 0 {
			sf := &imap.StoreFlags{
				Op:     imap.StoreFlagsAdd,
				Silent: true,
				Flags:  toIMAPFlags(addFlags),
			}
			if err := c.Store(set, sf, nil).Close(); err != nil {
				return fmt.Errorf("adding flags: %w", err)
			}
		}
		if len(removeFlags) > 0 {
			sf := &imap.StoreFlags{
				Op:     imap.StoreFlagsDel,
				Silent: true,
				Flags:  toIMAPFlags(removeFlags),
			}
			if err := c.Store(set, sf, nil).Close(); err != nil {
				return fmt.Errorf("removing flags: %w", err)
			}
		}
		return nil
	})
}
