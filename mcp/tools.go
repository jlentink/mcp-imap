package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	mcpgo "github.com/mark3labs/mcp-go/server"
	imapmanager "github.com/user/mcp-imap/imap"
)

// Helper functions for extracting typed values from the args map.

func getString(args map[string]any, key, def string) string {
	v, ok := args[key]
	if !ok {
		return def
	}
	s, ok := v.(string)
	if !ok {
		return def
	}
	return s
}

func getBool(args map[string]any, key string, def bool) bool {
	v, ok := args[key]
	if !ok {
		return def
	}
	b, ok := v.(bool)
	if !ok {
		return def
	}
	return b
}

func getInt(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok {
		return def
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i)
		}
	}
	return def
}

func getStringSlice(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok {
		return nil
	}
	switch val := v.(type) {
	case []string:
		return val
	case []any:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		// Try JSON array first.
		var arr []string
		if err := json.Unmarshal([]byte(val), &arr); err == nil {
			return arr
		}
		// Comma-separated.
		parts := strings.Split(val, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	return nil
}

func toJSON(v any) string {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf(`{"error": %q}`, err.Error())
	}
	return string(data)
}

func errResult(err error) *mcp.CallToolResult {
	return mcp.NewToolResultError(err.Error())
}

func okResult(v any) *mcp.CallToolResult {
	return mcp.NewToolResultText(toJSON(v))
}

func okMessage(msg string) *mcp.CallToolResult {
	return mcp.NewToolResultText(toJSON(map[string]string{"message": msg}))
}

// registerTools registers all MCP tools on the server.
func registerTools(srv *mcpgo.MCPServer, manager *imapmanager.Manager) {
	// account_list
	srv.AddTool(mcp.NewTool(
		"account_list",
		mcp.WithDescription("List all configured IMAP accounts"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		accounts := manager.GetConfig().Accounts
		type accountInfo struct {
			Name          string `json:"name"`
			IMAPHost      string `json:"imap_host"`
			IMAPUsername  string `json:"imap_username"`
			SMTPHost      string `json:"smtp_host"`
			ArchiveFolder string `json:"archive_folder"`
		}
		result := make([]accountInfo, len(accounts))
		for i, a := range accounts {
			result[i] = accountInfo{
				Name:          a.Name,
				IMAPHost:      a.IMAP.Host,
				IMAPUsername:  a.IMAP.Username,
				SMTPHost:      a.SMTP.Host,
				ArchiveFolder: a.ArchiveFolder,
			}
		}
		return okResult(result), nil
	})
	// email_list
	srv.AddTool(mcp.NewTool(
		"email_list",
		mcp.WithDescription("List emails in a mailbox with optional filtering and pagination"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("account", mcp.Description("Account name (uses first account if omitted)")),
		mcp.WithString("mailbox", mcp.Description("Mailbox name (default: INBOX)")),
		mcp.WithString("filter", mcp.Description("Filter: all, flagged, or unread (default: all)"), mcp.Enum("all", "flagged", "unread")),
		mcp.WithNumber("limit", mcp.Description("Maximum number of emails to return (default: 50)")),
		mcp.WithNumber("offset", mcp.Description("Number of emails to skip for pagination (default: 0)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")
		mailbox := getString(args, "mailbox", "INBOX")
		filterStr := getString(args, "filter", "all")
		limit := getInt(args, "limit", 50)
		offset := getInt(args, "offset", 0)

		filter := imapmanager.ListFilter(filterStr)
		if filter == "" {
			filter = imapmanager.FilterAll
		}

		emails, err := manager.ListEmails(account, mailbox, filter, limit, offset)
		if err != nil {
			return errResult(err), nil
		}
		return okResult(emails), nil
	})

	// email_get
	srv.AddTool(mcp.NewTool(
		"email_get",
		mcp.WithDescription("Get the full details of a single email including body and attachments"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("account", mcp.Description("Account name (uses first account if omitted)")),
		mcp.WithString("mailbox", mcp.Description("Mailbox name (default: INBOX)")),
		mcp.WithString("email_id", mcp.Description("Email UID"), mcp.Required()),
		mcp.WithBoolean("include_body", mcp.Description("Include body text (default: true)")),
		mcp.WithBoolean("include_attachments", mcp.Description("Include attachment metadata (default: true)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")
		mailbox := getString(args, "mailbox", "INBOX")
		emailID := getString(args, "email_id", "")
		if emailID == "" {
			return errResult(fmt.Errorf("email_id is required")), nil
		}

		detail, err := manager.GetEmail(account, mailbox, emailID)
		if err != nil {
			return errResult(err), nil
		}

		// Optionally strip body / attachments.
		includeBody := getBool(args, "include_body", true)
		includeAttachments := getBool(args, "include_attachments", true)
		if !includeBody {
			detail.BodyText = ""
			detail.BodyHTML = ""
		}
		if !includeAttachments {
			detail.Attachments = nil
		}

		return okResult(detail), nil
	})

	// email_move
	srv.AddTool(mcp.NewTool(
		"email_move",
		mcp.WithDescription("Move an email to a different mailbox"),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("account", mcp.Description("Account name")),
		mcp.WithString("mailbox", mcp.Description("Source mailbox"), mcp.Required()),
		mcp.WithString("email_id", mcp.Description("Email UID"), mcp.Required()),
		mcp.WithString("destination", mcp.Description("Destination mailbox name"), mcp.Required()),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")
		mailbox := getString(args, "mailbox", "INBOX")
		emailID := getString(args, "email_id", "")
		destination := getString(args, "destination", "")

		if emailID == "" {
			return errResult(fmt.Errorf("email_id is required")), nil
		}
		if destination == "" {
			return errResult(fmt.Errorf("destination is required")), nil
		}

		if err := manager.MoveEmail(account, mailbox, emailID, destination); err != nil {
			return errResult(err), nil
		}
		return okMessage(fmt.Sprintf("Email %s moved to %s", emailID, destination)), nil
	})

	// email_archive
	srv.AddTool(mcp.NewTool(
		"email_archive",
		mcp.WithDescription("Archive an email by moving it to the configured archive folder"),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("account", mcp.Description("Account name")),
		mcp.WithString("mailbox", mcp.Description("Source mailbox (default: INBOX)")),
		mcp.WithString("email_id", mcp.Description("Email UID"), mcp.Required()),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")
		mailbox := getString(args, "mailbox", "INBOX")
		emailID := getString(args, "email_id", "")

		if emailID == "" {
			return errResult(fmt.Errorf("email_id is required")), nil
		}

		if err := manager.ArchiveEmail(account, mailbox, emailID); err != nil {
			return errResult(err), nil
		}
		return okMessage(fmt.Sprintf("Email %s archived", emailID)), nil
	})

	// email_bulk_archive
	srv.AddTool(mcp.NewTool(
		"email_bulk_archive",
		mcp.WithDescription("Archive multiple emails in a single operation by moving them to the configured archive folder"),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("account", mcp.Description("Account name")),
		mcp.WithString("mailbox", mcp.Description("Source mailbox (default: INBOX)")),
		mcp.WithString("email_ids", mcp.Description("JSON array of email UIDs to archive, e.g. [\"43671\",\"43672\"]"), mcp.Required()),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")
		mailbox := getString(args, "mailbox", "INBOX")

		ids := getStringSlice(args, "email_ids")
		if len(ids) == 0 {
			return errResult(fmt.Errorf("email_ids must be a non-empty array")), nil
		}

		n, err := manager.BulkArchiveEmails(account, mailbox, ids)
		if err != nil {
			return errResult(err), nil
		}
		return okMessage(fmt.Sprintf("%d email(s) archived", n)), nil
	})

	// email_delete
	srv.AddTool(mcp.NewTool(
		"email_delete",
		mcp.WithDescription("Permanently delete an email (sets \\Deleted flag and expunges)"),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithString("account", mcp.Description("Account name")),
		mcp.WithString("mailbox", mcp.Description("Mailbox name (default: INBOX)")),
		mcp.WithString("email_id", mcp.Description("Email UID"), mcp.Required()),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")
		mailbox := getString(args, "mailbox", "INBOX")
		emailID := getString(args, "email_id", "")

		if emailID == "" {
			return errResult(fmt.Errorf("email_id is required")), nil
		}

		if err := manager.DeleteEmail(account, mailbox, emailID); err != nil {
			return errResult(err), nil
		}
		return okMessage(fmt.Sprintf("Email %s deleted", emailID)), nil
	})

	// email_draft
	srv.AddTool(mcp.NewTool(
		"email_draft",
		mcp.WithDescription("Save a draft email to the configured Drafts folder"),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithString("account", mcp.Description("Account name")),
		mcp.WithString("to", mcp.Description("Recipients (comma-separated or JSON array)")),
		mcp.WithString("cc", mcp.Description("CC recipients (comma-separated or JSON array)")),
		mcp.WithString("bcc", mcp.Description("BCC recipients (comma-separated or JSON array)")),
		mcp.WithString("subject", mcp.Description("Email subject")),
		mcp.WithString("body_text", mcp.Description("Plain text body")),
		mcp.WithString("body_html", mcp.Description("HTML body")),
		mcp.WithString("in_reply_to", mcp.Description("Message-ID of email being replied to")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()

		opts := imapmanager.SendOptions{
			Account:   getString(args, "account", ""),
			To:        getStringSlice(args, "to"),
			CC:        getStringSlice(args, "cc"),
			BCC:       getStringSlice(args, "bcc"),
			Subject:   getString(args, "subject", ""),
			BodyText:  getString(args, "body_text", ""),
			BodyHTML:  getString(args, "body_html", ""),
			InReplyTo: getString(args, "in_reply_to", ""),
		}

		if err := manager.SaveDraft(opts); err != nil {
			return errResult(err), nil
		}
		return okMessage("Draft saved"), nil
	})

	// email_send
	srv.AddTool(mcp.NewTool(
		"email_send",
		mcp.WithDescription("Send a new email"),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithString("account", mcp.Description("Account name")),
		mcp.WithString("to", mcp.Description("Recipients (comma-separated or JSON array)"), mcp.Required()),
		mcp.WithString("cc", mcp.Description("CC recipients (comma-separated or JSON array)")),
		mcp.WithString("bcc", mcp.Description("BCC recipients (comma-separated or JSON array)")),
		mcp.WithString("subject", mcp.Description("Email subject"), mcp.Required()),
		mcp.WithString("body_text", mcp.Description("Plain text body")),
		mcp.WithString("body_html", mcp.Description("HTML body")),
		mcp.WithString("in_reply_to", mcp.Description("Message-ID of email being replied to")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")
		subject := getString(args, "subject", "")

		to := getStringSlice(args, "to")
		if len(to) == 0 {
			toStr := getString(args, "to", "")
			if toStr == "" {
				return errResult(fmt.Errorf("to is required")), nil
			}
			to = []string{toStr}
		}

		opts := imapmanager.SendOptions{
			Account:   account,
			To:        to,
			CC:        getStringSlice(args, "cc"),
			BCC:       getStringSlice(args, "bcc"),
			Subject:   subject,
			BodyText:  getString(args, "body_text", ""),
			BodyHTML:  getString(args, "body_html", ""),
			InReplyTo: getString(args, "in_reply_to", ""),
		}

		if err := manager.SendEmail(opts); err != nil {
			return errResult(err), nil
		}
		return okMessage("Email sent successfully"), nil
	})

	// email_reply
	srv.AddTool(mcp.NewTool(
		"email_reply",
		mcp.WithDescription("Reply to an existing email, properly setting threading headers"),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithString("account", mcp.Description("Account name")),
		mcp.WithString("mailbox", mcp.Description("Mailbox containing the original email (default: INBOX)")),
		mcp.WithString("email_id", mcp.Description("Email UID of the message to reply to"), mcp.Required()),
		mcp.WithString("body_text", mcp.Description("Plain text reply body")),
		mcp.WithString("body_html", mcp.Description("HTML reply body")),
		mcp.WithBoolean("reply_all", mcp.Description("Reply to all recipients (default: false)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")
		mailbox := getString(args, "mailbox", "INBOX")
		emailID := getString(args, "email_id", "")
		replyAll := getBool(args, "reply_all", false)

		if emailID == "" {
			return errResult(fmt.Errorf("email_id is required")), nil
		}

		// Fetch the original email to build threading headers.
		original, err := manager.GetEmail(account, mailbox, emailID)
		if err != nil {
			return errResult(fmt.Errorf("fetching original email: %w", err)), nil
		}

		// Build reply subject.
		subject := original.Subject
		if !strings.HasPrefix(strings.ToLower(subject), "re:") {
			subject = "Re: " + subject
		}

		// Build recipient list: reply to From or Reply-To.
		var to []string
		replyTo := original.ReplyTo
		if len(replyTo) == 0 {
			replyTo = original.From
		}
		for _, addr := range replyTo {
			if addr.Email != "" {
				to = append(to, addr.Email)
			}
		}

		var cc []string
		if replyAll {
			// Add original To and CC, excluding our own address.
			acc, _ := manager.GetConfig().GetAccount(account)
			myEmail := ""
			if acc != nil {
				myEmail = acc.IMAP.Username
			}
			for _, addr := range original.To {
				if addr.Email != "" && addr.Email != myEmail {
					cc = append(cc, addr.Email)
				}
			}
			for _, addr := range original.CC {
				if addr.Email != "" && addr.Email != myEmail {
					cc = append(cc, addr.Email)
				}
			}
		}

		// Build References header by appending original MessageID.
		references := original.References
		if original.MessageID != "" {
			if references != "" {
				references = references + " " + original.MessageID
			} else {
				references = original.MessageID
			}
		}

		opts := imapmanager.SendOptions{
			Account:    account,
			To:         to,
			CC:         cc,
			Subject:    subject,
			BodyText:   getString(args, "body_text", ""),
			BodyHTML:   getString(args, "body_html", ""),
			InReplyTo:  original.MessageID,
			References: references,
		}

		if err := manager.SendEmail(opts); err != nil {
			return errResult(err), nil
		}
		return okMessage(fmt.Sprintf("Reply to email %s sent successfully", emailID)), nil
	})

	// email_set_flags
	srv.AddTool(mcp.NewTool(
		"email_set_flags",
		mcp.WithDescription("Add or remove flags on an email (seen, flagged, answered, deleted)"),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("account", mcp.Description("Account name")),
		mcp.WithString("mailbox", mcp.Description("Mailbox name (default: INBOX)")),
		mcp.WithString("email_id", mcp.Description("Email UID"), mcp.Required()),
		mcp.WithString("add_flags", mcp.Description("Flags to add as JSON array: [\"seen\",\"flagged\",\"answered\",\"deleted\"]")),
		mcp.WithString("remove_flags", mcp.Description("Flags to remove as JSON array")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")
		mailbox := getString(args, "mailbox", "INBOX")
		emailID := getString(args, "email_id", "")

		if emailID == "" {
			return errResult(fmt.Errorf("email_id is required")), nil
		}

		addFlags := getStringSlice(args, "add_flags")
		removeFlags := getStringSlice(args, "remove_flags")

		if err := manager.SetFlags(account, mailbox, emailID, addFlags, removeFlags); err != nil {
			return errResult(err), nil
		}
		return okMessage(fmt.Sprintf("Flags updated on email %s", emailID)), nil
	})

	// email_search
	srv.AddTool(mcp.NewTool(
		"email_search",
		mcp.WithDescription("Search for emails in a mailbox using subject, sender, recipient, body text, date range, or flag criteria"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("account", mcp.Description("Account name (uses first account if omitted)")),
		mcp.WithString("mailbox", mcp.Description("Mailbox to search (default: INBOX)")),
		mcp.WithString("subject", mcp.Description("Subject contains this text (case-insensitive)")),
		mcp.WithString("from", mcp.Description("Sender address or name contains this text")),
		mcp.WithString("to", mcp.Description("Recipient address or name contains this text")),
		mcp.WithString("body", mcp.Description("Body or header text contains this string")),
		mcp.WithString("since", mcp.Description("Return emails sent on or after this date (YYYY-MM-DD)")),
		mcp.WithString("before", mcp.Description("Return emails sent before this date (YYYY-MM-DD)")),
		mcp.WithString("has_flag", mcp.Description("Filter by flag: seen, unseen, flagged, answered"), mcp.Enum("seen", "unseen", "flagged", "answered")),
		mcp.WithNumber("limit", mcp.Description("Maximum number of results to return (default: 50)")),
		mcp.WithNumber("offset", mcp.Description("Number of results to skip for pagination (default: 0)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		opts := imapmanager.SearchOptions{
			Subject: getString(args, "subject", ""),
			From:    getString(args, "from", ""),
			To:      getString(args, "to", ""),
			Body:    getString(args, "body", ""),
			Since:   getString(args, "since", ""),
			Before:  getString(args, "before", ""),
			HasFlag: getString(args, "has_flag", ""),
			Limit:   getInt(args, "limit", 50),
			Offset:  getInt(args, "offset", 0),
		}

		account := getString(args, "account", "")
		mailbox := getString(args, "mailbox", "INBOX")

		emails, err := manager.SearchEmails(account, mailbox, opts)
		if err != nil {
			return errResult(err), nil
		}
		return okResult(emails), nil
	})

	// mailbox_list
	srv.AddTool(mcp.NewTool(
		"mailbox_list",
		mcp.WithDescription("List all mailboxes/folders for an account with message counts"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("account", mcp.Description("Account name (uses first account if omitted)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := req.GetArguments()
		account := getString(args, "account", "")

		mailboxes, err := manager.ListMailboxes(account)
		if err != nil {
			return errResult(err), nil
		}
		return okResult(mailboxes), nil
	})
}
