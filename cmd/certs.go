// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"fmt"
	"time"

	"kive/certs"

	"github.com/spf13/cobra"
)

var certsCmd = &cobra.Command{
	Use:   "certs",
	Short: "Manage the bucket TLS certificate authority",
}

var certsRotateCACmd = &cobra.Command{
	Use:   "rotate-ca",
	Short: "Rotate the bucket signing CA without a trust gap",
	Long: `Rotate secrets/ca.crt in three operator steps. This command only edits
secrets/ on the local bucket. It does not run build or deploy, and it does
not change a bucket hosted on kive server (kive push does not upload CA keys).

  status    Show the signing CA, trust bundle, and any pending CA.
  prepare   Mint secrets/ca.next.crt and append it to secrets/ca-trust.crt.
            Then: kive build && kive deploy
  activate  Make the pending CA the signer. The previous CA stays trusted.
            Then: kive build && kive deploy
  abort     Drop a pending CA that is not yet the signer.
  cleanup   Remove expired CAs from the trust bundle.
            --retire also removes still-valid old CAs once every generated
            leaf in KV is signed by the current CA.

If the signing CA is already expired, kive build fails. Run prepare and
activate back to back, then build and deploy. That accepts a brief trust gap.`,
}

var certsRotateCAStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show bucket CA rotation state",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		text, err := certs.RotationStatus(time.Now())
		if err != nil {
			return err
		}
		fmt.Fprint(cmdOutput(), text)
		return nil
	},
}

var certsRotateCAPrepareCmd = &cobra.Command{
	Use:   "prepare",
	Short: "Append a new CA to the trust bundle without changing the signer",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		text, err := certs.PrepareRotation(cmd.Context())
		if err != nil {
			return err
		}
		fmt.Fprintln(cmdOutput(), text)
		return nil
	},
}

var certsRotateCAActivateCmd = &cobra.Command{
	Use:   "activate",
	Short: "Switch the signing CA to the prepared pair",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		text, err := certs.ActivateRotation()
		if err != nil {
			return err
		}
		fmt.Fprintln(cmdOutput(), text)
		return nil
	},
}

var certsRotateCAAbortCmd = &cobra.Command{
	Use:   "abort",
	Short: "Discard a pending CA that is not yet the signer",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		text, err := certs.AbortRotation()
		if err != nil {
			return err
		}
		fmt.Fprintln(cmdOutput(), text)
		return nil
	},
}

var certsRotateCACleanupCmd = &cobra.Command{
	Use:   "cleanup",
	Short: "Remove old CAs from the trust bundle",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		retire, err := cmd.Flags().GetBool("retire")
		if err != nil {
			return err
		}
		text, err := certs.CleanupRotation(time.Now(), retire)
		if err != nil {
			return err
		}
		fmt.Fprintln(cmdOutput(), text)
		return nil
	},
}

func init() {
	certsRotateCACleanupCmd.Flags().Bool("retire", false, "Also remove still-valid CAs that are not the signer, once generated leaves chain to the current CA")
	certsRotateCACmd.AddCommand(certsRotateCAStatusCmd)
	certsRotateCACmd.AddCommand(certsRotateCAPrepareCmd)
	certsRotateCACmd.AddCommand(certsRotateCAActivateCmd)
	certsRotateCACmd.AddCommand(certsRotateCAAbortCmd)
	certsRotateCACmd.AddCommand(certsRotateCACleanupCmd)
	certsCmd.AddCommand(certsRotateCACmd)
	kiveCmd.AddCommand(certsCmd)
}
