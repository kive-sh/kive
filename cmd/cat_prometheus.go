// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"kive/cat"

	"github.com/spf13/cobra"
)

var catPrometheusCmd = &cobra.Command{
	Use:   "prometheus",
	Short: "Show _prometheus/ catalog (scrape, alerts, runbooks, dashboards)",
	Long: `List jobs that ship _prometheus/ content from the build catalog.

Use get to print one file under job/_prometheus/.
Use scrape to preview expanded scrape configs (same as deploy {{ scrapeConfigs }}).`,
	Run: runCatPrometheusList,
}

var catPrometheusGetCmd = &cobra.Command{
	Use:   "get <job> <path>",
	Short: "Print a file under job/_prometheus/",
	Long: `Path is relative to _prometheus/, for example:
  scrape.yaml  (or shorthand: scrape)
  alerts/slo.yaml
  runbooks/ApiDown.md
  dashboards/overview.md

Reads from the build catalog when available; otherwise from workspace/jobs/<job>/_prometheus/.`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		if err := cat.PrometheusGet(args[0], args[1]); err != nil {
			cliFatalln(err)
		}
	},
}

var catPrometheusScrapeCmd = &cobra.Command{
	Use:   "scrape",
	Short: "Print expanded scrape configs (deploy preview)",
	Run:   runCatPrometheusScrape,
}

func runCatPrometheusList(cmd *cobra.Command, _ []string) {
	jobsStr, _ := cmd.Flags().GetString("jobs")
	if err := cat.Prometheus(jobsStr); err != nil {
		cliFatalln(err)
	}
}

func runCatPrometheusScrape(cmd *cobra.Command, _ []string) {
	jobsStr, _ := cmd.Flags().GetString("jobs")
	if err := cat.PrometheusScrape(jobsStr); err != nil {
		cliFatalln(err)
	}
}

func init() {
	catCmd.AddCommand(catPrometheusCmd)
	catPrometheusCmd.AddCommand(catPrometheusGetCmd)
	catPrometheusCmd.AddCommand(catPrometheusScrapeCmd)
	catPrometheusCmd.Flags().String("jobs", "", "Comma-separated job names")
	catPrometheusScrapeCmd.Flags().String("jobs", "", "Comma-separated job names")
}
