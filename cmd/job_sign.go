// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"fmt"
	"os"
	"time"

	"kive/bucket"
	"kive/jobsign"

	"github.com/spf13/cobra"
)

var jobSignCmd = &cobra.Command{
	Use:   "sign <job>",
	Short: "Sign a job's source content",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runJobSign(args[0])
	},
}

var jobSignGenerateCACertCmd = &cobra.Command{
	Use:   "generate-ca-cert",
	Short: "Generate the configured job signing CA",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runJobSignGenerateCA()
	},
}

func runJobSign(jobName string) error {
	conf, err := bucket.GetKiveConf()
	if err != nil {
		return err
	}
	certPath, keyPath, _, err := bucket.JobSignerPaths(conf)
	if err != nil {
		return err
	}
	if err := bucket.CheckJobSignerPrivateKeyPermissions(keyPath); err != nil {
		return err
	}
	certPEM, err := readSignerFile(certPath)
	if err != nil {
		return fmt.Errorf("read job signer certificate: %w", err)
	}
	keyPEM, err := readSignerFile(keyPath)
	if err != nil {
		return fmt.Errorf("read job signer key: %w", err)
	}
	snapshot, err := jobsign.Capture(jobName)
	if err != nil {
		return err
	}
	bundle, result, err := jobsign.Sign(snapshot, certPEM, keyPEM)
	if err != nil {
		return err
	}
	target, err := jobsign.AtomicWriteSignature(jobName, bundle)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmdOutput(), "signed job=%s vendor=%q sha256=%s certificate=%s\n",
		jobName, result.Signer, result.Digest, target)
	return nil
}

func runJobSignGenerateCA() error {
	conf, err := bucket.GetKiveConf()
	if err != nil {
		return err
	}
	certPath, keyPath, signerName, err := bucket.JobSignerPaths(conf)
	if err != nil {
		return err
	}
	if err := jobsign.GenerateCA(certPath, keyPath, signerName, time.Now()); err != nil {
		return err
	}
	fmt.Fprintf(cmdOutput(), "generated job signer certificate=%s key=%s\n", certPath, keyPath)
	fmt.Fprintln(cmdOutput(), "distribute only the public .crt file to bucket operators")
	return nil
}

var readSignerFile = os.ReadFile

func cmdOutput() *os.File {
	return os.Stdout
}

func init() {
	jobCmd.AddCommand(jobSignCmd)
	jobSignCmd.AddCommand(jobSignGenerateCACertCmd)
}
