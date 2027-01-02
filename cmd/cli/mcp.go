package cli

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/mcpserver"
)

var (
	mcpServerURL          string
	mcpAllowWrites        bool
	mcpAllowCatalogWrites bool
	mcpAllowScans         bool
)

// mcpCmd serves scanorama's inventory to MCP clients over stdio.
var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Serve the inventory to an MCP client (Claude Desktop, Claude Code) over stdio",
	Long: `Serve scanorama's host inventory as Model Context Protocol tools on stdin and
stdout, for an MCP client such as Claude Desktop or Claude Code to start. The
assistant reads the evidence (names, ports, banners, resolved identity) and helps
identify hosts; scanorama calls no model itself.

It talks to a scanorama server through the REST API like the other CLI
commands: --server (default: SCANORAMA_SERVER_URL, or the API address in the
config file) and the API key in SCANORAMA_API_KEY, SCANORAMA_CLI_API_KEY or
SCANORAMA_API_KEY_FILE. SCANORAMA_CA_FILE names a PEM file of CA certificates
to trust for an https server, in addition to the system's.

Only read tools are offered by default. --allow-writes adds tools that set a
host's identity, role, OS, custom name, tags and notes and that reclassify hosts.
They refuse to run against a server with authentication disabled.
Local rule tools require api.auth_enabled: true. To save a preview, pass
--allow-catalog-writes here. A server with api.allow_catalog_writes: false refuses it.
--allow-scans adds start_host_scan, which sends traffic on the network.`,
	Example: `  SCANORAMA_API_KEY_FILE=/path/to/api-key scanorama mcp --server https://scanorama.lan
  scanorama mcp --server https://scanorama.example.com --allow-writes`,
	Args: cobra.NoArgs,
	RunE: runMCP,
	// A runtime error (no key, server unreachable) is not a usage mistake.
	SilenceUsage: true,
}

func init() {
	rootCmd.AddCommand(mcpCmd)
	mcpCmd.Flags().StringVar(&mcpServerURL, "server", "",
		"scanorama server URL, e.g. http://localhost:8080 "+
			"(default: SCANORAMA_SERVER_URL, or the API address in the config file)")
	mcpCmd.Flags().BoolVar(&mcpAllowWrites, "allow-writes", false,
		"offer tools that change hosts (identity, role, OS, name, tags, notes, reclassify)")
	mcpCmd.Flags().BoolVar(&mcpAllowCatalogWrites, "allow-catalog-writes", false,
		"offer confirmation of private product rule changes after preview")
	mcpCmd.Flags().BoolVar(&mcpAllowScans, "allow-scans", false,
		"offer start_host_scan, which scans a host")
}

func runMCP(cmd *cobra.Command, _ []string) error {
	// stdout carries the protocol: logs go to stderr.
	logger, err := logging.New(logging.Config{
		Level: logging.LevelWarn, Format: logging.FormatText, Output: logging.OutputStderr,
	})
	if err != nil {
		return fmt.Errorf("set up logging: %w", err)
	}
	logging.SetDefault(logger)
	slog.SetDefault(logger.Logger)

	server, err := mcpServerAddress()
	if err != nil {
		return err
	}
	key, err := mcpAPIKey()
	if err != nil {
		return err
	}
	client, err := newMCPClient(server, key)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if mcpAllowWrites || mcpAllowCatalogWrites || mcpAllowScans {
		warnIfAuthDisabled(ctx, client)
	}
	s := mcpserver.New(client, mcpserver.Options{
		AllowCatalogWrites: mcpAllowCatalogWrites,
		AllowWrites:        mcpAllowWrites, AllowScans: mcpAllowScans, Version: version,
	})
	if err := s.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		return fmt.Errorf("mcp server: %w", err)
	}
	return nil
}

// newMCPClient returns a client for server. It connects like Go's default
// HTTP client, and also trusts the CA certificates in SCANORAMA_CA_FILE.
func newMCPClient(server, key string) (*mcpserver.Client, error) {
	serverURL, err := parseServerURL(server)
	if err != nil {
		return nil, err
	}
	tlsConfig, err := clientTLSConfig(serverURL)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConfig
	hc := &http.Client{Timeout: apiRequestTimeout, Transport: transport}
	return mcpserver.NewClient(serverURL.String(), key, version, hc)
}

// mcpServerAddress is --server, SCANORAMA_SERVER_URL or the API address in the
// config file.
func mcpServerAddress() (string, error) {
	if mcpServerURL != "" {
		return mcpServerURL, nil
	}
	server, err := apiServerURL()
	if err != nil {
		return "", fmt.Errorf("no --server or %s given: %w", serverURLEnv, err)
	}
	return server, nil
}

// warnIfAuthDisabled tells the operator at start that write tools will
// refuse every call. Each write checks again, so this is only a hint.
func warnIfAuthDisabled(ctx context.Context, c *mcpserver.Client) {
	enabled, err := c.AuthEnabled(ctx)
	if err != nil {
		slog.Warn("could not check whether the server requires authentication", "error", err)
		return
	}
	if !enabled {
		slog.Warn(mcpserver.ErrAuthDisabled.Error())
	}
}

// apiKeyFileEnv names a file holding the API key.
const apiKeyFileEnv = "SCANORAMA_API_KEY_FILE"

// mcpAPIKey returns the API key from the environment. When the key comes
// from SCANORAMA_API_KEY_FILE it says why the file could not be used, and
// warns when other users can read it.
func mcpAPIKey() (string, error) {
	path := os.Getenv(apiKeyFileEnv)
	fromFile := path != "" && os.Getenv("SCANORAMA_API_KEY") == "" && os.Getenv("SCANORAMA_CLI_API_KEY") == ""
	if !fromFile {
		return getAPIKeyFromSources(), nil
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return "", fmt.Errorf("%s must be an absolute path to the API key file", apiKeyFileEnv)
	}
	info, err := os.Stat(clean)
	if err != nil {
		return "", fmt.Errorf("%s: %w", apiKeyFileEnv, err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		slog.Warn("the API key file is readable by other users; chmod 600 it", "path", clean)
	}
	key := getAPIKeyFromSources()
	if key == "" {
		return "", fmt.Errorf("%s: %s is empty or unreadable", apiKeyFileEnv, clean)
	}
	return key, nil
}
