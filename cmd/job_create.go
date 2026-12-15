// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/spf13/cobra"
	"kive/bucket"
	"kive/workspace"
)

//go:embed Makefile
var makefile []byte

//go:embed Makefile.compose
var composeMakefile []byte

//go:embed docker-compose.yml.tpl
var composeTemplate []byte

//go:embed .dockerignore.compose
var composeDockerignore []byte

//go:embed Makefile.systemd
var systemdMakefile []byte

//go:embed job.service
var systemdUnit []byte

//go:embed job.service.d/harden.conf
var systemdHarden []byte

//go:embed Makefile.quadlet
var quadletMakefile []byte

//go:embed Makefile.podman
var podmanMakefile []byte

//go:embed kube.yml.tpl
var quadletKubeYAML []byte

type jobCreateOptions struct {
	jobTemplate string
	selectors   string
	runtime     string
}

type jobScaffoldFile struct {
	name    string
	content []byte
	mode    os.FileMode
}

var jobCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Creates job",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		flags := cmd.Flags()
		jobTemplate, _ := flags.GetString("job-template")
		selectorComma, _ := flags.GetString("selectors")
		runtime, _ := flags.GetString("runtime")
		if err := runJobCreate(args[0], jobCreateOptions{
			jobTemplate: jobTemplate,
			selectors:   selectorComma,
			runtime:     runtime,
		}); err != nil {
			cliFatal(err)
		}
	},
}

func runJobCreate(job string, opts jobCreateOptions) error {
	if err := workspace.ValidateJobName(job); err != nil {
		return err
	}

	switch opts.runtime {
	case "", "compose", "systemd", "quadlet", "podman":
	default:
		return fmt.Errorf("%w: unsupported runtime %q (expected compose, systemd, quadlet, or podman)", bucket.ErrInvalidJob, opts.runtime)
	}
	if opts.jobTemplate != "" {
		if opts.selectors != "" {
			return fmt.Errorf("%w: --selectors cannot be used with --job-template", bucket.ErrInvalidJob)
		}
		if opts.runtime != "" {
			return fmt.Errorf("%w: --runtime cannot be used with --job-template", bucket.ErrInvalidJob)
		}
		return workspace.CopyJobFromTemplate(opts.jobTemplate, job)
	}

	jobDir := path.Join(bucket.WorkspaceLocation, "jobs", job)
	if _, err := statPath(jobDir); err == nil {
		return fmt.Errorf("job directory already exists: %s", job)
	} else if !os.IsNotExist(err) {
		return err
	}

	var selectors []string
	if len(opts.selectors) > 0 {
		for _, s := range strings.Split(opts.selectors, ",") {
			s = strings.TrimSpace(s)
			if s != "" {
				selectors = append(selectors, s)
			}
		}
	}
	manifest := workspace.Manifest{
		Version:   "1.0",
		Selectors: selectors,
	}
	if opts.runtime == "quadlet" {
		manifest.Kube = &workspace.Kube{Description: job}
	}
	manifestContent := []byte(workspace.EmitJobConf(manifest))

	files := []jobScaffoldFile{
		{name: workspace.JobConfName, content: manifestContent, mode: 0o644},
		{name: "Makefile", content: makefile, mode: 0o644},
	}
	switch opts.runtime {
	case "compose":
		files[1].content = composeMakefile
		files = append(files,
			jobScaffoldFile{name: "docker-compose.yml.tpl", content: composeTemplate, mode: 0o644},
			jobScaffoldFile{name: ".dockerignore", content: composeDockerignore, mode: 0o644},
		)
	case "systemd":
		files[1].content = substituteJobScaffold(systemdMakefile, job)
		files = append(files,
			jobScaffoldFile{
				name:    "job.service",
				content: substituteJobScaffold(systemdUnit, job),
				mode:    0o644,
			},
			jobScaffoldFile{
				name:    path.Join("job.service.d", "harden.conf"),
				content: systemdHarden,
				mode:    0o644,
			},
		)
	case "quadlet":
		files[1].name = "Makefile.bt"
		files[1].content = quadletMakefile
		files = append(files,
			jobScaffoldFile{
				name:    "kube.yml.tpl",
				content: substituteJobScaffold(quadletKubeYAML, job),
				mode:    0o644,
			},
		)
	case "podman":
		files[1].content = podmanMakefile
		files = append(files,
			jobScaffoldFile{
				name:    "kube.yml.tpl",
				content: substituteJobScaffold(quadletKubeYAML, job),
				mode:    0o644,
			},
		)
	}

	if err := mkdirAll(jobDir, 0o755); err != nil {
		return err
	}
	for _, file := range files {
		dest := path.Join(jobDir, file.name)
		if err := mkdirAll(path.Dir(dest), 0o755); err != nil {
			return errors.Join(err, os.RemoveAll(jobDir))
		}
		if err := writeFile(dest, file.content, file.mode); err != nil {
			return errors.Join(err, os.RemoveAll(jobDir))
		}
	}
	return nil
}

var (
	statPath  = os.Stat
	mkdirAll  = os.MkdirAll
	writeFile = os.WriteFile
)

func substituteJobScaffold(content []byte, job string) []byte {
	s := strings.ReplaceAll(string(content), "{{JOB_NAME}}", job)
	s = strings.ReplaceAll(s, "{{POD_NAME}}", "kive-"+strings.ReplaceAll(job, "_", "-"))
	return []byte(s)
}

func init() {
	jobCmd.AddCommand(jobCreateCmd)
	jobCreateCmd.Flags().String("job-template", "", "copy job from templates/<name>/")
	jobCreateCmd.Flags().String("runtime", "", "scaffold runtime (compose, systemd, quadlet, or podman)")
	jobCreateCmd.Flags().StringP("selectors", "s", "", "comma seperated selectors")
	// TODO: other manifest input for ease access.
}
