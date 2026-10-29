// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"time"

	"kive/edit"

	"github.com/spf13/cobra"
)

const editShutdownTimeout = 30 * time.Second

var editCmd = &cobra.Command{
	Use:   "edit",
	Short: "Local bucket configurator UI (loopback, no auth)",
	Long: `Start a loopback-only HTTP UI to configure the current bucket.

Configure workers, import or clone jobs, size reservations, and edit
kive.conf / push.conf / webhook.conf / observe.conf / promotion.conf.
Validate runs a real kive build. Bind address must be loopback (default
127.0.0.1:9091). No authentication — refuse non-loopback addresses.`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		addr, _ := cmd.Flags().GetString("addr")
		openBrowser, _ := cmd.Flags().GetBool("open")
		srv, err := edit.New(edit.Options{Addr: addr})
		if err != nil {
			cliFatalln(err)
		}

		ctx, stop := notifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		errCh := make(chan error, 1)
		go func() {
			errCh <- listenCmdEditFn(srv)
		}()

		url := "http://" + srv.Addr()
		fmt.Fprintf(os.Stdout, "kive edit listening on %s\n", url)
		if openBrowser {
			go openSystemBrowser(url)
		}

		select {
		case err := <-errCh:
			if err != nil {
				cliFatalln(err)
			}
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), editShutdownTimeout)
			defer cancel()
			if err := stopCmdEditFn(srv, shutdownCtx); err != nil {
				cliFatalln("edit shutdown:", err)
			}
			if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
				cliFatalln(err)
			}
		}
	},
}

func listenCmdEdit(srv *edit.Server) error { return srv.ListenAndServe() }

func stopCmdEdit(srv *edit.Server, ctx context.Context) error { return srv.Shutdown(ctx) }

var (
	listenCmdEditFn = listenCmdEdit
	stopCmdEditFn   = stopCmdEdit
)

func openSystemBrowser(url string) {
	var cmd *exec.Cmd
	switch runtimeGOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func init() {
	editCmd.Flags().String("addr", "127.0.0.1:9091", "loopback listen address")
	editCmd.Flags().Bool("open", true, "open the system browser")
	kiveCmd.AddCommand(editCmd)
}
