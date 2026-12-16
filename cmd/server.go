// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"kive/bucket"
	"kive/server"

	"github.com/spf13/cobra"
)

const serverShutdownTimeout = 30 * time.Second

var serverCmd = &cobra.Command{
	Use:   "server",
	Short: "Run the multi-bucket ops control plane (HTTP API + UI)",
	Long: `Start an HTTP server that manages kive buckets under a server root.

Each bucket is a 6-character [0-9a-z] directory containing bucket.json and a kive bucket.
Refuse to start if --root is itself a bucket directory.

Non-secret settings load from <root>/kive.server.conf (TOML). Override with
flags or env. Bearer token is required via --token or KIVE_SERVE_TOKEN (never
stored in the conf file). Optional failure webhook via KIVE_SERVE_WEBHOOK_URL
or webhook_file / --webhook-file (block conf; URL never stored in the conf file). Optional
ClickHouse observe DSN via KIVE_CLICKHOUSE_DSN / --clickhouse-dsn or
clickhouse_dsn_file / --clickhouse-dsn-file (DSN never stored in the conf file).
One server process owns the root. Each bucket catalog is SQLite at data/kive.db.
Default listen address is 127.0.0.1:9090 (loopback). Non-loopback addresses require TLS.

MCP is served at /mcp on the same listener (Streamable HTTP, same bearer
token). Read tools are always on. build, deploy, health_check, promote,
cancel, run_command, hooks, and worker facts, uptime, and sysstat are
registered only with --mcp-actions, KIVE_MCP_ACTIONS, or mcp_actions(true)
in kive.server.conf.`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		opts, err := serverOptionsFromCmd(cmd)
		if err != nil {
			cliFatalln(err)
		}
		srv, err := server.New(opts)
		if err != nil {
			cliFatalln(err)
		}

		ctx, stop := notifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		errCh := make(chan error, 1)
		go func() {
			errCh <- listenCmdServerFn(srv)
		}()

		select {
		case err := <-errCh:
			if err != nil {
				cliFatalln(err)
			}
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), serverShutdownTimeout)
			defer cancel()
			if err := stopCmdServerFn(srv, shutdownCtx); err != nil {
				cliFatalln("server shutdown:", err)
			}
			if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
				cliFatalln(err)
			}
		}
	},
}

// serverOptionsFromCmd merges kive.server.conf, env, and explicit CLI flags.
// Precedence: built-in default → conf → env → flag.
func serverOptionsFromCmd(cmd *cobra.Command) (server.Options, error) {
	root, _ := cmd.Flags().GetString("root")
	if root == "" {
		root = os.Getenv("KIVE_SERVE_ROOT")
	}
	if root == "" {
		root = "."
	}

	conf, err := server.LoadServerConf(root)
	if err != nil {
		return server.Options{}, err
	}

	opts := server.Options{Root: root, MaxConcurrentOps: server.DefaultMaxConcurrentOps}
	if err := applyServerConf(&opts, conf); err != nil {
		return server.Options{}, err
	}

	if v := os.Getenv("KIVE_SERVE_WEBHOOK_FILE"); v != "" {
		opts.WebhookFile = v
	}
	if v := os.Getenv("KIVE_SERVE_WEBHOOK_URL"); v != "" {
		opts.WebhookURL = v
	}
	if v := os.Getenv("KIVE_CLICKHOUSE_DSN_FILE"); v != "" {
		opts.ClickHouseDSNFile = v
	}
	if v := os.Getenv("KIVE_CLICKHOUSE_DSN"); v != "" {
		opts.ClickHouseDSN = v
	}
	if v := os.Getenv("KIVE_SERVE_TRUSTED_PROXY"); v != "" {
		opts.TrustedProxy = isTruthyEnv(v)
	}
	if v := os.Getenv("KIVE_MCP_ACTIONS"); v != "" {
		opts.MCPActions = isTruthyEnv(v)
	}

	token, _ := cmd.Flags().GetString("token")
	if token == "" {
		token = os.Getenv("KIVE_SERVE_TOKEN")
	}
	opts.Token = token

	if cmd.Flags().Changed("addr") {
		opts.Addr, _ = cmd.Flags().GetString("addr")
	}
	if cmd.Flags().Changed("tls-cert") {
		opts.TLSCert, _ = cmd.Flags().GetString("tls-cert")
	}
	if cmd.Flags().Changed("tls-key") {
		opts.TLSKey, _ = cmd.Flags().GetString("tls-key")
	}
	if cmd.Flags().Changed("max-concurrent-ops") {
		n, _ := cmd.Flags().GetInt("max-concurrent-ops")
		opts.MaxConcurrentOps = n
	}
	if cmd.Flags().Changed("webhook-file") {
		opts.WebhookFile, _ = cmd.Flags().GetString("webhook-file")
	}
	if cmd.Flags().Changed("clickhouse-dsn-file") {
		opts.ClickHouseDSNFile, _ = cmd.Flags().GetString("clickhouse-dsn-file")
	}
	if cmd.Flags().Changed("clickhouse-dsn") {
		opts.ClickHouseDSN, _ = cmd.Flags().GetString("clickhouse-dsn")
	}
	if cmd.Flags().Changed("trusted-proxy") {
		opts.TrustedProxy, _ = cmd.Flags().GetBool("trusted-proxy")
	}
	if cmd.Flags().Changed("mcp-actions") {
		opts.MCPActions, _ = cmd.Flags().GetBool("mcp-actions")
	}
	if cmd.Flags().Changed("probe-source-ip") {
		v, _ := cmd.Flags().GetString("probe-source-ip")
		if err := os.Setenv(bucket.EnvProbeSourceIPs, v); err != nil {
			return server.Options{}, err
		}
	}

	return opts, nil
}

func listenCmdServer(srv *server.Server) error { return srv.ListenAndServe() }

func stopCmdServer(srv *server.Server, ctx context.Context) error { return srv.Shutdown(ctx) }

var (
	applyServerConf   = server.ApplyServerConf
	listenCmdServerFn = listenCmdServer
	stopCmdServerFn   = stopCmdServer
)

// isTruthyEnv interprets common truthy strings for boolean environment flags.
func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func init() {
	serverCmd.Flags().String("root", "", "server root directory (default: KIVE_SERVE_ROOT or .)")
	serverCmd.Flags().String("addr", "127.0.0.1:9090", "listen address (overrides kive.server.conf)")
	serverCmd.Flags().String("token", "", "bearer token (or KIVE_SERVE_TOKEN)")
	serverCmd.Flags().String("tls-cert", "", "TLS certificate PEM path (overrides kive.server.conf)")
	serverCmd.Flags().String("tls-key", "", "TLS private key PEM path (overrides kive.server.conf)")
	serverCmd.Flags().Int("max-concurrent-ops", server.DefaultMaxConcurrentOps, "max concurrent bucket ops server-wide; default 2; 0=unlimited (overrides kive.server.conf)")
	serverCmd.Flags().String("webhook-file", "", "path to block-conf file of run webhook entries (or KIVE_SERVE_WEBHOOK_FILE); plain URL via KIVE_SERVE_WEBHOOK_URL")
	serverCmd.Flags().String("clickhouse-dsn", "", "ClickHouse HTTP DSN for observe logs UI (or KIVE_CLICKHOUSE_DSN)")
	serverCmd.Flags().String("clickhouse-dsn-file", "", "path to file containing ClickHouse HTTP DSN (or KIVE_CLICKHOUSE_DSN_FILE); also clickhouse_dsn_file in kive.server.conf")
	serverCmd.Flags().Bool("trusted-proxy", false, "trust X-Forwarded-Proto/X-Forwarded-For from a reverse proxy (or KIVE_SERVE_TRUSTED_PROXY; also trusted_proxy in kive.server.conf)")
	serverCmd.Flags().Bool("mcp-actions", false, "register MCP tools that start runs (build, deploy, health_check, promote, cancel, run_command, hooks, worker probes; or KIVE_MCP_ACTIONS; also mcp_actions in kive.server.conf)")
	serverCmd.Flags().String("probe-source-ip", "", "comma-separated IPv4 probe sources for worker metrics_acl, or off (or KIVE_PROBE_SOURCE_IPS)")

	kiveCmd.AddCommand(serverCmd)
}
