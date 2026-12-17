// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"context"
	"fmt"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
	"kive/workspace"

	"github.com/spf13/cobra"
)

var secretsCmd = &cobra.Command{
	Use:   "secrets",
	Short: "Manage job secrets declared in the secrets block",
}

var secretsRotateCmd = &cobra.Command{
	Use:   "rotate <job>",
	Short: "Request password rotation for the next deploy",
	Long: `Set each rotate("…") flag in the job's secrets block to "requested".

The next deploy regenerates those secrets, stages the flag, and after
readiness / post_deploy finishes the rotation (applied digests and clearing
the flag). Read the prior value with getSecret "name" -1. Kits may keep a
thin hook_rotate_password for role gates.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		job := args[0]
		if err := workspace.ValidateJobName(job); err != nil {
			cliFatalln(err)
		}
		if err := requestJobSecretRotation(job); err != nil {
			cliFatalln(err)
		}
	},
}

func requestJobSecretRotation(job string) error {
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
	db, err := data.OpenBucketStore(true)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	tx, err := db.Begin(context.Background())
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := data.CheckReleaseStamp(tx); err != nil {
		return err
	}
	if err := initSecretKV(tx); err != nil {
		return err
	}

	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		return err
	}
	wrote, err := kv.RequestSecretRotation(job, manifest.Secrets)
	if err != nil {
		return err
	}
	if err := persistSecretKV(tx); err != nil {
		return err
	}
	if err := commitSecretRotationFn(tx); err != nil {
		return bucket.DatabaseError(err)
	}
	if wrote {
		fmt.Printf("password rotation requested for %s; next deploy will update passwords\n", job)
	} else {
		fmt.Printf("password rotation already requested or staged for %s\n", job)
	}
	return nil
}

var (
	initSecretKV    = kv.Initialize
	persistSecretKV = kv.PersistToSessionTransaction
)

func commitSecretRotation(tx store.Tx) error { return tx.Commit() }

var commitSecretRotationFn = commitSecretRotation

func init() {
	kiveCmd.AddCommand(secretsCmd)
	secretsCmd.AddCommand(secretsRotateCmd)
}
