// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"kive/build"
	"kive/push"

	"github.com/spf13/cobra"
)

var (
	pushToken   string
	pushTimeout time.Duration

	pushRollbackRevision string
	pushServerDeploy     bool
	pushLabel            string
	pushCACert           string
	pushSkipTLSVerify    bool
)

var pushCmd = &cobra.Command{
	Use:   "push",
	Short: "Push locally built content to a server bucket",
	Long: `Upload a tar of bundle.json, kive.conf, and workspace/root
confs as a source bundle. The server replaces
kive.conf, workspace, and templates while preserving its operational data, logs,
and secrets.

The target server URL and bucket id (6-char) are read from push.conf at the bucket root
(push { server("…"); bucket_id("…"); }). There is no server URL argument or
--bucket flag.

Always runs a local catalog build first, then uploads. The server always runs a
catalog build after committing the new source and streams Activity logs back to
this client until the run ends. Use --server-deploy to also deploy on the server
in the same push run. Optional --label attaches a unique overall version alias
to the retained source revision.

Subcommands list retained source revisions or roll back to the last successful
revision without a new local upload.

Use --ca-cert or --skip-tls-verify when the server uses a private or self-signed TLS certificate.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := push.LoadConfig()
		if err != nil {
			return err
		}
		token := push.ResolveToken(pushToken)
		if err := build.Execute(); err != nil {
			return err
		}
		tlsOpts, err := pushTLSFromFlags()
		if err != nil {
			return err
		}
		if err := runPushUpload(cmd.Context(), push.Options{
			ServerURL: cfg.ServerURL,
			BucketID:  cfg.BucketID,
			Token:     token,
			Timeout:   pushTimeout,
			Label:     pushLabel,
			Build:     true,
			Deploy:    pushServerDeploy,
			TLS:       tlsOpts,
		}); err != nil {
			return err
		}
		if pushServerDeploy {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "push succeeded; server build and deploy completed")
		} else {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "push succeeded; server build completed")
		}
		return nil
	},
}

var pushRevisionsCmd = &cobra.Command{
	Use:   "revisions",
	Short: "Show current vs last-successful source revisions on a server bucket",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := push.LoadConfig()
		if err != nil {
			return err
		}
		tlsOpts, err := pushTLSFromFlags()
		if err != nil {
			return err
		}
		result, err := runPushListRevisions(cmd.Context(), push.RevisionOptions{
			ServerURL: cfg.ServerURL,
			BucketID:  cfg.BucketID,
			Token:     push.ResolveToken(pushToken),
			Timeout:   pushTimeout,
			TLS:       tlsOpts,
		})
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		_, _ = fmt.Fprintf(out, "current\t%s\n", result.Current)
		_, _ = fmt.Fprintf(out, "last_successful\t%s\n", result.LastSuccessful)
		if len(result.Revisions) == 0 {
			_, _ = fmt.Fprintln(out, "(no retained revisions)")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "PUSH_HASH\tLABEL\tBUILD_RESULT\tKIND\tPRODUCER\tCREATED")
		for _, rev := range result.Revisions {
			label := rev.Label
			if label == "" {
				label = "-"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
				rev.PushHash, label, rev.BuildResult, rev.Kind, rev.ProducerBuildHash, rev.CreatedAt)
		}
		return tw.Flush()
	},
}

var pushRollbackCmd = &cobra.Command{
	Use:   "rollback",
	Short: "Roll a server bucket's source back to a retained revision and rebuild",
	Long: `Restores a retained source revision on the server (default: last successful),
runs build, and waits for completion. Does not deploy.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := push.LoadConfig()
		if err != nil {
			return err
		}
		tlsOpts, err := pushTLSFromFlags()
		if err != nil {
			return err
		}
		if err := runPushRollback(cmd.Context(), push.RevisionOptions{
			ServerURL: cfg.ServerURL,
			BucketID:  cfg.BucketID,
			Token:     push.ResolveToken(pushToken),
			Timeout:   pushTimeout,
			Revision:  pushRollbackRevision,
			TLS:       tlsOpts,
		}); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "rollback succeeded; server build completed")
		return nil
	},
}

var (
	runPushUpload        = push.Execute
	runPushListRevisions = push.ListRevisions
	runPushRollback      = push.Rollback
)

func pushTLSFromFlags() (push.TLS, error) {
	if strings.TrimSpace(pushCACert) != "" && pushSkipTLSVerify {
		return push.TLS{}, fmt.Errorf("push: --ca-cert and --skip-tls-verify are mutually exclusive")
	}
	if pushSkipTLSVerify {
		_, _ = fmt.Fprintln(os.Stderr, "warning: TLS certificate verification is disabled")
	}
	return push.TLS{CACert: pushCACert, SkipVerify: pushSkipTLSVerify}, nil
}

func registerPushTLSFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&pushCACert, "ca-cert", "", "PEM CA bundle to trust for the server certificate (added to system roots)")
	cmd.Flags().BoolVar(&pushSkipTLSVerify, "skip-tls-verify", false, "skip server TLS certificate verification (insecure)")
	cmd.MarkFlagsMutuallyExclusive("ca-cert", "skip-tls-verify")
}

func init() {
	pushCmd.Flags().StringVar(&pushToken, "token", "", "server bearer token (or KIVE_SERVE_TOKEN)")
	pushCmd.Flags().DurationVar(&pushTimeout, "timeout", 30*time.Minute, "upload and server follow-on timeout")
	pushCmd.Flags().BoolVar(&pushServerDeploy, "server-deploy", false, "also deploy after the server build and stream Activity logs")
	pushCmd.Flags().StringVar(&pushLabel, "label", "", "optional overall version label for this revision (unique among retained revisions)")
	registerPushTLSFlags(pushCmd)

	for _, sub := range []*cobra.Command{pushRevisionsCmd, pushRollbackCmd} {
		sub.Flags().StringVar(&pushToken, "token", "", "server bearer token (or KIVE_SERVE_TOKEN)")
		sub.Flags().DurationVar(&pushTimeout, "timeout", 30*time.Minute, "request timeout")
		registerPushTLSFlags(sub)
		pushCmd.AddCommand(sub)
	}
	pushRollbackCmd.Flags().StringVar(&pushRollbackRevision, "revision", "", "retained revision hash (default: last successful)")

	kiveCmd.AddCommand(pushCmd)
}
