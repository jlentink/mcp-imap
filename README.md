# mcp-imap

An MCP (Model Context Protocol) server that exposes IMAP email operations as tools for AI assistants like Claude. Supports multiple accounts, Dovecot-optimised, and ships with a web UI for configuration.

## Features

- **Multiple accounts** — configure as many IMAP/SMTP accounts as needed
- **Read & manage email** — list, get, move, archive, delete, flag
- **Send email** — compose, reply (with correct threading headers), reply-all
- **Mailbox browsing** — list all folders with message counts
- **Search** — full IMAP search by subject, sender, recipient, body text, date range, or flag
- **Filters** — unread-only, flagged-only, or all
- **Hot reload** — config changes are picked up without restarting
- **Config UI** — built-in web interface to manage accounts
- **Transports** — stdio (for Claude Desktop) and Streamable HTTP

## Installation

### Download a release

Download the latest binary for your platform from the [Releases](../../releases) page and place it somewhere on your `$PATH`, e.g.:

```bash
# macOS (Apple Silicon)
curl -L https://github.com/user/mcp-imap/releases/latest/download/mcp-imap_Darwin_arm64.tar.gz | tar xz
mv mcp-imap /usr/local/bin/
```

### Build from source

Requires Go 1.22+.

```bash
git clone https://github.com/user/mcp-imap.git
cd mcp-imap
just build          # binary written to ./dist/mcp-imap
```

## Configuration

The config file lives at `~/.config/mcp-imap/config.toml`.

### Using the config UI

The easiest way to configure accounts is through the built-in web interface:

```bash
mcp-imap --ui
# Config UI available at http://localhost:3456
```

Open http://localhost:3456 in your browser, add your accounts, and click **Save Config**. The UI will test the connection before saving.

### Manual configuration

Create `~/.config/mcp-imap/config.toml`:

```toml
[[accounts]]
name = "personal"
archive_folder = "Archive"   # optional, default: "Archive"

[accounts.imap]
host     = "mail.example.com"
port     = 993
username = "you@example.com"
password = "your-password"
tls      = true

[accounts.smtp]
host     = "mail.example.com"
port     = 587
username = "you@example.com"
password = "your-password"
tls      = false
starttls = true

[[accounts]]
name = "work"

[accounts.imap]
host     = "imap.company.com"
port     = 993
username = "you@company.com"
password = "your-password"
tls      = true

[accounts.smtp]
host     = "smtp.company.com"
port     = 465
username = "you@company.com"
password = "your-password"
tls      = true   # implicit TLS on port 465
starttls = false
```

**Port conventions:**
| Port | Protocol |
|------|----------|
| 993 | IMAP over TLS (`tls = true`) |
| 143 | IMAP with STARTTLS (`tls = false`) |
| 465 | SMTP over TLS (`tls = true`) |
| 587 | SMTP with STARTTLS (`starttls = true`) |

## Adding to Claude Desktop (stdio)

1. Make sure `mcp-imap` is on your PATH or note its full path:

   ```bash
   which mcp-imap
   # e.g. /usr/local/bin/mcp-imap
   ```

2. Open the Claude Desktop config file:

   | Platform | Path |
   |----------|------|
   | macOS | `~/Library/Application Support/Claude/claude_desktop_config.json` |
   | Windows | `%APPDATA%\Claude\claude_desktop_config.json` |

3. Add the server under `mcpServers`:

   ```json
   {
     "mcpServers": {
       "mcp-imap": {
         "command": "/usr/local/bin/mcp-imap",
         "args": []
       }
     }
   }
   ```

   If you need to point to a custom config file:

   ```json
   {
     "mcpServers": {
       "mcp-imap": {
         "command": "/usr/local/bin/mcp-imap",
         "args": ["--config", "/path/to/config.toml"]
       }
     }
   }
   ```

4. Restart Claude Desktop. The email tools should appear in the tool picker.

## Streamable HTTP transport

For use with other MCP clients or reverse proxies:

```bash
mcp-imap --transport http --port 8080
# MCP IMAP server listening on :8080/mcp
```

The single endpoint is `POST /mcp`.

Environment variable equivalents:

```bash
MCPIMAP_TRANSPORT=http MCPIMAP_PORT=8080 mcp-imap
```

## Available tools

| Tool | Description | Read-only |
|------|-------------|-----------|
| `account_list` | List configured accounts | ✅ |
| `mailbox_list` | List all folders with message counts | ✅ |
| `email_list` | List emails with optional filters (`all` / `unread` / `flagged`) and pagination | ✅ |
| `email_search` | Search emails by subject, sender, recipient, body, date range, or flag | ✅ |
| `email_get` | Full email detail — headers, body, attachments, message-id | ✅ |
| `email_send` | Send a new email (plain text, HTML, or both) | — |
| `email_reply` | Reply to an email with correct threading headers | — |
| `email_draft` | Save a draft to the Drafts folder | — |
| `email_move` | Move an email to another folder | — |
| `email_archive` | Move to the configured archive folder | — |
| `email_bulk_archive` | Archive multiple emails in one operation | — |
| `email_set_flags` | Add or remove flags (`seen`, `flagged`, `answered`, `deleted`) | — |
| `email_delete` | Permanently delete (expunge) an email | ⚠️ destructive |

### Example: listing unread emails

```
email_list(mailbox="INBOX", filter="unread", limit=10)
```

### Example: searching emails

```
email_search(mailbox="INBOX", from="alice@example.com", since="2026-01-01")
email_search(mailbox="INBOX", subject="invoice", has_flag="unseen")
email_search(mailbox="INBOX", body="project kickoff", before="2026-03-01", limit=20)
```

`email_search` parameters:

| Parameter | Description |
|-----------|-------------|
| `account` | Account name (uses first account if omitted) |
| `mailbox` | Mailbox to search (default: `INBOX`) |
| `subject` | Subject contains this text |
| `from` | Sender address or name contains this text |
| `to` | Recipient address or name contains this text |
| `body` | Full-text search across headers and body |
| `since` | Sent on or after this date (`YYYY-MM-DD`) |
| `before` | Sent before this date (`YYYY-MM-DD`) |
| `has_flag` | `seen`, `unseen`, `flagged`, or `answered` |
| `limit` | Max results (default: 50) |
| `offset` | Skip N results for pagination |

All criteria are combined with AND and evaluated server-side.

### Example: getting email detail

```
email_get(email_id="43671", mailbox="INBOX")
```

Returns:

```json
{
  "email_id": "43671",
  "subject": "Hello",
  "from": [{ "name": "Alice", "email": "alice@example.com" }],
  "to":   [{ "name": "Bob",   "email": "bob@example.com" }],
  "date": "2026-03-28T10:00:00+01:00",
  "flags": ["\\Seen"],
  "flagged": false,
  "seen": true,
  "message_id": "<abc123@mail.example.com>",
  "body_text": "Hi Bob, ...",
  "attachments": []
}
```

## Development

```bash
just build      # build binary to ./dist/mcp-imap
just run-stdio  # run with stdio transport
just run-http   # run with HTTP transport on :8080
just ui         # open config UI on :3456
just tidy       # go mod tidy
```
