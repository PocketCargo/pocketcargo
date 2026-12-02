package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"

	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostruntime"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostsetup"
	"github.com/spf13/cobra"
)

func newHostInstallCommand() *cobra.Command {
	var owner, keyFile string
	var dryRun bool
	command := &cobra.Command{Use: "install", Short: "Prepare a dedicated Rootless account (one-time administrator step)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		var key []byte
		var err error
		if keyFile != "" {
			key, err = os.ReadFile(keyFile)
			if err != nil {
				return err
			}
		}
		script, err := hostsetup.AdminScript(owner, key)
		if err != nil {
			return err
		}
		if dryRun {
			_, err = cmd.OutOrStdout().Write([]byte(script))
			return err
		}
		if runtime.GOOS != "linux" || os.Geteuid() != 0 {
			return errors.New("host install requires sudo on the Linux host; use --dry-run to inspect the script")
		}
		process := exec.CommandContext(cmd.Context(), "/bin/bash", "-s")
		process.Stdin = bytes.NewReader([]byte(script))
		process.Stdout = cmd.OutOrStdout()
		process.Stderr = cmd.ErrOrStderr()
		return process.Run()
	}}
	command.Flags().StringVar(&owner, "user", "", "Dedicated ordinary runtime account (required)")
	command.Flags().StringVar(&keyFile, "public-key-file", "", "Append this SSH public key without replacing existing authorized_keys")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Print the administrator preparation script without changing the host")
	return command
}

func newHostInitCommand() *cobra.Command {
	var bundle hostsetup.Bundle
	var toolsImage string
	var release, manifest, manifestSHA, cache string
	command := &cobra.Command{Use: "init", Short: "Initialize or inspect Rootless Docker as its ordinary owner", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		manual := false
		for _, flag := range []string{"docker-archive", "docker-sha256", "rootless-archive", "rootless-sha256", "tools-image"} {
			manual = manual || cmd.Flags().Changed(flag)
		}
		explicit := cmd.Flags().Changed("release") || cmd.Flags().Changed("release-manifest") || cmd.Flags().Changed("release-manifest-sha256")
		if manual && explicit {
			return errors.New("choose release-based init or explicit local bundles/tools, not both")
		}
		var report hostruntime.Report
		var err error
		if manual {
			report, err = hostsetup.Initialize(cmd.Context(), bundle, toolsImage)
		} else {
			options := releaseassets.FromEnvironment(buildinfo.Version)
			if cmd.Flags().Changed("release") {
				options.Version = release
			}
			if cmd.Flags().Changed("release-manifest") {
				options.ManifestSource = manifest
			}
			if cmd.Flags().Changed("release-manifest-sha256") {
				options.ManifestSHA256 = manifestSHA
			}
			if cmd.Flags().Changed("release-cache") {
				options.CacheDir = cache
			}
			report, err = hostsetup.InitializeRelease(cmd.Context(), options, explicit)
		}
		if report.Profile != nil || len(report.Checks) > 0 {
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			if encodeErr := encoder.Encode(report); encodeErr != nil {
				return encodeErr
			}
		}
		return err
	}}
	command.Flags().StringVar(&release, "release", "", "Exact PocketCargo release (defaults to this binary's version)")
	command.Flags().StringVar(&manifest, "release-manifest", "", "Versioned installation manifest: HTTPS URL or verified local file")
	command.Flags().StringVar(&manifestSHA, "release-manifest-sha256", "", "Optional expected installation manifest SHA256")
	command.Flags().StringVar(&cache, "release-cache", "", "Private cache directory for verified release assets")
	command.Flags().StringVar(&bundle.DockerArchive, "docker-archive", "", "Verified Docker static .tgz bundle")
	command.Flags().StringVar(&bundle.DockerSHA256, "docker-sha256", "", "Expected Docker archive SHA256")
	command.Flags().StringVar(&bundle.RootlessArchive, "rootless-archive", "", "Verified Docker rootless extras .tgz bundle")
	command.Flags().StringVar(&bundle.RootlessSHA256, "rootless-sha256", "", "Expected rootless extras archive SHA256")
	command.Flags().StringVar(&toolsImage, "tools-image", "", "Pinned runtime tools image for subsequent host attachment")
	return command
}
