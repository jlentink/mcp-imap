package ui

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"

	log "github.com/jlentink/yaglogger"

	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/user/mcp-imap/config"
)

//go:embed static
var staticFiles embed.FS

// Handler returns an http.Handler that serves the config UI.
func Handler(cfgPath string) http.Handler {
	cfgFile, err := config.ConfigPath()
	if err == nil && cfgPath == "" {
		cfgPath = cfgFile
	}
	log.Info("Config UI started, config file: %s", cfgPath)

	mux := http.NewServeMux()

	// Serve static files.
	staticFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(fmt.Sprintf("failed to create static sub-fs: %v", err))
	}
	fileServer := http.FileServer(http.FS(staticFS))
	mux.Handle("/static/", http.StripPrefix("/static/", fileServer))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.ServeFileFS(w, r, staticFS, "index.html")
	})

	// API endpoints.
	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleGetConfig(w, r, cfgPath)
		case http.MethodPut:
			handlePutConfig(w, r, cfgPath)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/test", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		handleTestConnection(w, r)
	})

	return mux
}

// maskedConfig returns a copy of the config with passwords replaced by "****".
func maskedConfig(cfg *config.Config) *config.Config {
	masked := *cfg
	masked.Accounts = make([]config.AccountConfig, len(cfg.Accounts))
	for i, acc := range cfg.Accounts {
		masked.Accounts[i] = acc
		masked.Accounts[i].IMAP.Password = "****"
		masked.Accounts[i].SMTP.Password = "****"
	}
	return &masked
}

func handleGetConfig(w http.ResponseWriter, r *http.Request, cfgPath string) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Error("GET /api/config failed to load: %v", err)
		http.Error(w, fmt.Sprintf("loading config: %v", err), http.StatusInternalServerError)
		return
	}
	log.Info("GET /api/config — %d account(s)", len(cfg.Accounts))
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(maskedConfig(cfg))
}

func handlePutConfig(w http.ResponseWriter, r *http.Request, cfgPath string) {
	// Load existing config to preserve passwords.
	existing, err := config.Load(cfgPath)
	if err != nil {
		existing = &config.Config{}
	}

	var incoming config.Config
	if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
		log.Error("PUT /api/config failed to parse request body: %v", err)
		http.Error(w, fmt.Sprintf("parsing request: %v", err), http.StatusBadRequest)
		return
	}

	// Merge passwords: if incoming password is "****", keep the existing one.
	for i := range incoming.Accounts {
		acc := &incoming.Accounts[i]
		if acc.IMAP.Password == "****" || acc.IMAP.Password == "" {
			for _, ex := range existing.Accounts {
				if ex.Name == acc.Name {
					acc.IMAP.Password = ex.IMAP.Password
					break
				}
			}
		}
		if acc.SMTP.Password == "****" || acc.SMTP.Password == "" {
			for _, ex := range existing.Accounts {
				if ex.Name == acc.Name {
					acc.SMTP.Password = ex.SMTP.Password
					break
				}
			}
		}
		// Apply defaults.
		if acc.IMAP.Port == 0 {
			acc.IMAP.Port = 993
		}
		if acc.SMTP.Port == 0 {
			acc.SMTP.Port = 587
		}
		if acc.ArchiveFolder == "" {
			acc.ArchiveFolder = "Archive"
		}
	}

	if err := config.Save(&incoming, cfgPath); err != nil {
		log.Error("PUT /api/config failed to save to %s: %v", cfgPath, err)
		http.Error(w, fmt.Sprintf("saving config: %v", err), http.StatusInternalServerError)
		return
	}

	names := make([]string, len(incoming.Accounts))
	for i, a := range incoming.Accounts {
		names[i] = fmt.Sprintf("%s (%s)", a.Name, a.IMAP.Host)
	}
	log.Info("PUT /api/config — saved %d account(s) to %s: %v", len(incoming.Accounts), cfgPath, names)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"message": "Config saved successfully"})
}

// testRequest is the payload for POST /api/test.
type testRequest struct {
	Account config.AccountConfig `json:"account"`
}

func handleTestConnection(w http.ResponseWriter, r *http.Request) {
	var req testRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Error("POST /api/test failed to parse request: %v", err)
		http.Error(w, fmt.Sprintf("parsing request: %v", err), http.StatusBadRequest)
		return
	}

	acc := req.Account
	host := fmt.Sprintf("%s:%d", acc.IMAP.Host, acc.IMAP.Port)
	log.Info("POST /api/test — testing connection to %s as %s", acc.IMAP.Host, acc.IMAP.Username)

	opts := &imapclient.Options{}
	var (
		c   *imapclient.Client
		err error
	)

	if acc.IMAP.TLS {
		c, err = imapclient.DialTLS(host, opts)
	} else {
		c, err = imapclient.DialStartTLS(host, opts)
	}

	w.Header().Set("Content-Type", "application/json")

	if err != nil {
		log.Error("POST /api/test — connection to %s failed: %v", acc.IMAP.Host, err)
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{
			"success": "false",
			"error":   fmt.Sprintf("connection failed: %v", err),
		})
		return
	}
	defer c.Close()

	if err := c.Login(acc.IMAP.Username, acc.IMAP.Password).Wait(); err != nil {
		log.Error("POST /api/test — login to %s as %s failed: %v", acc.IMAP.Host, acc.IMAP.Username, err)
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]string{
			"success": "false",
			"error":   fmt.Sprintf("login failed: %v", err),
		})
		return
	}

	_ = c.Logout().Wait()
	log.Info("POST /api/test — connection to %s as %s successful", acc.IMAP.Host, acc.IMAP.Username)

	json.NewEncoder(w).Encode(map[string]string{
		"success": "true",
		"message": fmt.Sprintf("Successfully connected to %s as %s", acc.IMAP.Host, acc.IMAP.Username),
	})
}
