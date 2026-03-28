package mcp

import (
	"context"
	"os"

	mcpgo "github.com/mark3labs/mcp-go/server"
	imapmanager "github.com/user/mcp-imap/imap"
)

// NewServer creates a new MCP server with all email tools registered.
func NewServer(manager *imapmanager.Manager) *mcpgo.MCPServer {
	srv := mcpgo.NewMCPServer(
		"mcp-imap",
		"1.0.0",
	)

	registerTools(srv, manager)

	return srv
}

// StartStdio starts the MCP server using stdio transport.
func StartStdio(srv *mcpgo.MCPServer) error {
	stdioSrv := mcpgo.NewStdioServer(srv)
	return stdioSrv.Listen(context.Background(), os.Stdin, os.Stdout)
}

// StartStreamableHTTP starts the MCP server using Streamable HTTP transport on the given address.
// The MCP endpoint is served under /mcp.
func StartStreamableHTTP(srv *mcpgo.MCPServer, addr string) error {
	httpServer := mcpgo.NewStreamableHTTPServer(srv,
		mcpgo.WithEndpointPath("/mcp"),
	)
	return httpServer.Start(addr)
}
