package main

import (
	"fmt"
	"net/http"
	"os"

	log "github.com/jlentink/yaglogger"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/user/mcp-imap/config"
	imapmanager "github.com/user/mcp-imap/imap"
	mcpserver "github.com/user/mcp-imap/mcp"
	"github.com/user/mcp-imap/ui"
)

func main() {
	v := viper.New()
	v.SetEnvPrefix("MCPIMAP")
	v.AutomaticEnv()

	var cfgPath string

	root := &cobra.Command{
		Use:   "mcp-imap",
		Short: "MCP server for IMAP email access",
		Long:  "An MCP (Model Context Protocol) server that exposes IMAP email operations as tools.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if v.GetBool("ui") {
				uiPort := v.GetInt("ui-port")
				fmt.Fprintf(os.Stderr, "Config UI available at http://localhost:%d\n", uiPort)
				return http.ListenAndServe(fmt.Sprintf(":%d", uiPort), ui.Handler(cfgPath))
			}

			cfg, err := config.Load(cfgPath)
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}

			manager := imapmanager.NewManager(cfg)
			defer manager.Close()

			if err := config.Watch(cfgPath, func(newCfg *config.Config, err error) {
				if err != nil {
					log.Error("Config hot reload failed: %v", err)
					return
				}
				manager.UpdateConfig(newCfg)
				log.Info("Config reloaded (%d account(s))", len(newCfg.Accounts))
			}); err != nil {
				log.Warn("Could not watch config file: %v", err)
			}

			srv := mcpserver.NewServer(manager)

			switch v.GetString("transport") {
			case "http":
				addr := fmt.Sprintf(":%d", v.GetInt("port"))
				fmt.Fprintf(os.Stderr, "MCP IMAP server listening on %s/mcp\n", addr)
				return mcpserver.StartStreamableHTTP(srv, addr)
			default: // "stdio"
				return mcpserver.StartStdio(srv)
			}
		},
	}

	root.PersistentFlags().StringVar(&cfgPath, "config", "", "Config file path (default: ~/.config/mcp-imap/config.toml)")

	root.Flags().String("transport", "stdio", "Transport type: stdio or http (env: MCPIMAP_TRANSPORT)")
	root.Flags().Int("port", 8080, "SSE server port (env: MCPIMAP_PORT)")
	root.Flags().Bool("ui", false, "Start the config UI web server (env: MCPIMAP_UI)")
	root.Flags().Int("ui-port", 3456, "Config UI server port (env: MCPIMAP_UI_PORT)")

	v.BindPFlag("transport", root.Flags().Lookup("transport"))
	v.BindPFlag("port", root.Flags().Lookup("port"))
	v.BindPFlag("ui", root.Flags().Lookup("ui"))
	v.BindPFlag("ui-port", root.Flags().Lookup("ui-port"))

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}
