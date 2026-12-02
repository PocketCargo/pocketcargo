package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/domain"
	"github.com/pocketcargo/pocketcargo/internal/runtime/hostsetup"
	"github.com/spf13/cobra"
)

// Host diagnostics run without loading the application, database or .env file.
func newHostCommand() *cobra.Command {
	root := &cobra.Command{Use: "host", Short: "Inspect host runtime prerequisites", SilenceUsage: true, SilenceErrors: true}
	var address, user, keyFile, fingerprint string
	var port int
	doctor := &cobra.Command{Use: "doctor", Short: "Check an existing rootless Docker installation without modifying it", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		host := &domain.Host{AccessMode: domain.AccessModeLocal}
		if address != "" {
			if user == "" || keyFile == "" {
				return errors.New("remote doctor requires --user and --identity")
			}
			if port < 1 || port > 65535 {
				return errors.New("port must be between 1 and 65535")
			}
			key, err := os.ReadFile(keyFile)
			if err != nil {
				return fmt.Errorf("read SSH identity: %w", err)
			}
			host.AccessMode = domain.AccessModeSSH
			host.IP = address
			host.SSHUser = user
			host.SSHPort = port
			host.SSHKey = string(key)
			host.SSHKeyFingerprint = fingerprint
		} else if user != "" || keyFile != "" || fingerprint != "" {
			return errors.New("SSH options require --address")
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 45*time.Second)
		defer cancel()
		report, err := hostsetup.Probe(ctx, host, "")
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(cmd.OutOrStdout())
		encoder.SetIndent("", "  ")
		if err = encoder.Encode(report); err != nil {
			return err
		}
		if !report.RuntimeAvailable {
			return errors.New("rootless runtime prerequisites are incomplete")
		}
		return nil
	}}
	doctor.Flags().StringVar(&address, "address", "", "SSH host address (omit for local Linux)")
	doctor.Flags().StringVar(&user, "user", "", "Runtime owner SSH account")
	doctor.Flags().IntVar(&port, "port", 22, "SSH port")
	doctor.Flags().StringVar(&keyFile, "identity", "", "SSH private key file (never included in output)")
	doctor.Flags().StringVar(&fingerprint, "fingerprint", "", "Expected SHA256 SSH host fingerprint; first observation is reported if omitted")
	root.AddCommand(doctor, newHostInstallCommand(), newHostInitCommand())
	return root
}
