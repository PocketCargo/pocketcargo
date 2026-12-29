package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pocketcargo/pocketcargo/internal/buildinfo"
	"github.com/pocketcargo/pocketcargo/internal/controlplaneinstall"
	"github.com/spf13/cobra"
)

type installModeChoice struct {
	value controlplaneinstall.TLSMode
	label string
}

func newInstallCommand() *cobra.Command {
	var version, sourceDir, binaryPath, uiArchive, checksums string
	var dryRun bool
	command := &cobra.Command{
		Use:          "install",
		Short:        "Install and configure the PocketCargo control plane on Linux with systemd",
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unexpected arguments: %v", args)
			}
			reader := bufio.NewReader(command.InOrStdin())
			out := command.OutOrStdout()
			version = strings.TrimSpace(version)
			if version == "" {
				version = strings.TrimSpace(buildinfo.Version)
			}
			if !dryRun && (version == "" || version == "dev") {
				return errors.New("release version is required; use the published install.sh or pass --version vX.Y.Z")
			}
			if dryRun && version == "" {
				version = "dev"
			}
			if !dryRun {
				if os.Geteuid() != 0 {
					return errors.New("installation requires root; run with sudo")
				}
				if _, err := os.Stat("/run/systemd/system"); err != nil {
					return errors.New("systemd is required for this installer")
				}
			}
			fmt.Fprintln(out, "PocketCargo control-plane installer")
			fmt.Fprintf(out, "Version: %s\n\n", version)

			opts := controlplaneinstall.Options{
				Version:         version,
				SourceDir:       sourceDir,
				BinaryPath:      binaryPath,
				UIArchivePath:   uiArchive,
				ChecksumsPath:   checksums,
				BackupRetention: 7,
				DryRun:          dryRun,
			}

			mode, err := promptInstallMode(reader, out)
			if err != nil {
				return err
			}
			opts.TLSMode = mode
			switch mode {
			case controlplaneinstall.ModeCaddyAuto, controlplaneinstall.ModeCaddyCert,
				controlplaneinstall.ModeGoAuto, controlplaneinstall.ModeGoCert:
				domain, err := promptDomain(reader, out)
				if err != nil {
					return err
				}
				opts.Domain = domain
				opts.PublicURL = "https://" + domain
				if mode == controlplaneinstall.ModeCaddyCert || mode == controlplaneinstall.ModeGoCert {
					certFile, err := promptFile(reader, out, "TLS certificate file path")
					if err != nil {
						return err
					}
					keyFile, err := promptFile(reader, out, "TLS private key file path")
					if err != nil {
						return err
					}
					opts.CertFile = certFile
					opts.KeyFile = keyFile
				}
			case controlplaneinstall.ModeProxy:
				defaultURL := "http://" + detectLocalIP() + ":8090"
				publicURL, err := promptPublicURL(reader, out, defaultURL)
				if err != nil {
					return err
				}
				opts.PublicURL = publicURL
			case controlplaneinstall.ModeHTTP:
				defaultURL := "http://" + detectLocalIP()
				publicURL, err := promptPublicURL(reader, out, defaultURL)
				if err != nil {
					return err
				}
				opts.PublicURL = publicURL
				fmt.Fprintln(out, "Warning: HTTP on port 80 is intended only for internal networks or testing.")
			}

			dataExists := false
			if info, err := os.Lstat(filepath.Join(controlplaneinstall.DataDir, "data.db")); err == nil && info.Mode().IsRegular() {
				dataExists = true
			} else if err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("inspect existing PocketCargo data: %w", err)
			}
			hasExistingUser := false
			if dataExists {
				hasExistingUser, err = controlplaneinstall.HasCoreUser(command.Context(), controlplaneinstall.DataDir)
				if err != nil {
					return fmt.Errorf("inspect existing PocketCargo data: %w", err)
				}
			}
			if hasExistingUser {
				fmt.Fprintln(out, "Existing PocketCargo data and user found; preserving current users and configured secrets.")
			} else {
				if dataExists {
					fmt.Fprintln(out, "Existing PocketCargo data found without a configured user; creating the initial user.")
				}
				email, err := promptAdminEmail(reader, out)
				if err != nil {
					return err
				}
				password, err := promptNewPassword(reader, out)
				if err != nil {
					return err
				}
				name, err := promptDisplayName(reader, out)
				if err != nil {
					return err
				}
				opts.AdminEmail = email
				opts.AdminPassword = password
				opts.AdminName = name
			}

			retention, err := promptRetention(reader, out)
			if err != nil {
				return err
			}
			opts.BackupRetention = retention

			ports := firewallPortsForMode(mode)
			if len(ports) > 0 && ufwActive(command.Context()) {
				allow, err := promptBool(reader, out, fmt.Sprintf("UFW is active; allow TCP ports %s?", strings.Join(ports, ", ")), true)
				if err != nil {
					return err
				}
				if allow {
					opts.OpenFirewall = true
					opts.FirewallPorts = ports
				}
			}

			if !dryRun {
				proceed, err := promptBool(reader, out, "Proceed with installation?", true)
				if err != nil {
					return err
				}
				if !proceed {
					fmt.Fprintln(out, "Installation cancelled.")
					return nil
				}
			}
			opts.Normalize()
			return controlplaneinstall.Install(command.Context(), opts, out)
		},
	}
	command.Flags().StringVar(&version, "version", "", "Release version being installed (passed by install.sh)")
	command.Flags().StringVar(&sourceDir, "source-dir", "", "Directory containing verified release binary, UI archive, and checksums.txt")
	command.Flags().StringVar(&binaryPath, "binary", "", "Path to the PocketCargo control-plane binary")
	command.Flags().StringVar(&uiArchive, "ui-archive", "", "Path to the matching pocketcargo-ui-<version>.zip archive")
	command.Flags().StringVar(&checksums, "checksums", "", "Path to the release checksums.txt file")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Print the generated configuration without changing the host")
	return command
}

func promptInstallMode(reader *bufio.Reader, out io.Writer) (controlplaneinstall.TLSMode, error) {
	choices := []installModeChoice{
		{controlplaneinstall.ModeCaddyAuto, "Caddy automatic HTTPS (install/configure Caddy; PocketCargo listens on 127.0.0.1:8090) [recommended]"},
		{controlplaneinstall.ModeCaddyCert, "Caddy with a custom certificate (PocketCargo listens on 127.0.0.1:8090)"},
		{controlplaneinstall.ModeGoAuto, "PocketCargo built-in automatic HTTPS (listens on ports 80/443 directly)"},
		{controlplaneinstall.ModeGoCert, "PocketCargo built-in custom certificate (listens on ports 80/443 directly)"},
		{controlplaneinstall.ModeProxy, "Reverse proxy only (PocketCargo listens on 127.0.0.1:8090; removes a previously installer-managed Caddy site, leaves other Caddy config untouched)"},
		{controlplaneinstall.ModeHTTP, "HTTP port 80 only (internal/testing use only)"},
	}
	fmt.Fprintln(out, "HTTPS and frontend configuration:")
	for index, choice := range choices {
		fmt.Fprintf(out, "  %d) %s\n", index+1, choice.label)
	}
	for {
		line, err := promptString(reader, out, "Select an option", "1")
		if err != nil {
			return "", err
		}
		line = strings.TrimSpace(strings.ToLower(line))
		if number, parseErr := strconv.Atoi(line); parseErr == nil {
			if number >= 1 && number <= len(choices) {
				return choices[number-1].value, nil
			}
		} else {
			for _, choice := range choices {
				if line == string(choice.value) {
					return choice.value, nil
				}
			}
		}
		fmt.Fprintf(out, "Invalid option %q\n", line)
	}
}

func promptDomain(reader *bufio.Reader, out io.Writer) (string, error) {
	for {
		value, err := promptRequiredString(reader, out, "Public domain (for example pc.example.com)", "")
		if err != nil {
			return "", err
		}
		if err := controlplaneinstall.ValidateDomain(value); err != nil {
			fmt.Fprintln(out, err)
			continue
		}
		return strings.TrimSpace(value), nil
	}
}

func promptFile(reader *bufio.Reader, out io.Writer, label string) (string, error) {
	for {
		value, err := promptRequiredString(reader, out, label, "")
		if err != nil {
			return "", err
		}
		info, statErr := os.Stat(value)
		if statErr != nil || !info.Mode().IsRegular() {
			fmt.Fprintf(out, "%s must be a readable regular file\n", label)
			continue
		}
		return strings.TrimSpace(value), nil
	}
}

func promptPublicURL(reader *bufio.Reader, out io.Writer, defaultValue string) (string, error) {
	for {
		value, err := promptString(reader, out, "Public URL for hosts and backup agents", defaultValue)
		if err != nil {
			return "", err
		}
		if err := controlplaneinstall.ValidatePublicURL(value); err != nil {
			fmt.Fprintln(out, err)
			continue
		}
		return strings.TrimRight(strings.TrimSpace(value), "/"), nil
	}
}

func promptAdminEmail(reader *bufio.Reader, out io.Writer) (string, error) {
	for {
		email, err := promptRequiredString(reader, out, "Initial PocketCargo user email", "")
		if err != nil {
			return "", err
		}
		email = strings.ToLower(strings.TrimSpace(email))
		if validInstallEmail(email) {
			return email, nil
		}
		fmt.Fprintln(out, "Enter a valid email address with a registered domain (at most 255 characters)")
	}
}

func validInstallEmail(email string) bool {
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || parsed.Name != "" || len(email) > 255 {
		return false
	}
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return false
	}
	domain := email[at+1:]
	if !strings.Contains(domain, ".") {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
				return false
			}
		}
	}
	return true
}

func promptDisplayName(reader *bufio.Reader, out io.Writer) (string, error) {
	for {
		name, err := promptString(reader, out, "Display name (optional)", "")
		if err != nil {
			return "", err
		}
		name = strings.TrimSpace(name)
		if utf8.RuneCountInString(name) <= 255 {
			return name, nil
		}
		fmt.Fprintln(out, "Display name must be at most 255 characters")
	}
}

func promptNewPassword(reader *bufio.Reader, out io.Writer) (string, error) {
	for {
		first, err := promptHiddenPassword(reader, out, "Initial user password")
		if err != nil {
			return "", err
		}
		first = strings.TrimSpace(first)
		passwordLength := utf8.RuneCountInString(first)
		if passwordLength < 8 || len(first) > 72 {
			fmt.Fprintln(out, "Password must be at least 8 characters and at most 72 bytes")
			continue
		}
		second, err := promptHiddenPassword(reader, out, "Confirm password")
		if err != nil {
			return "", err
		}
		if first != strings.TrimSpace(second) {
			fmt.Fprintln(out, "Passwords do not match")
			continue
		}
		return first, nil
	}
}

func promptHiddenPassword(reader *bufio.Reader, out io.Writer, label string) (string, error) {
	fmt.Fprintf(out, "%s: ", label)
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		stty := exec.Command("stty", "-echo")
		stty.Stdin = os.Stdin
		if err := stty.Run(); err == nil {
			defer func() {
				restore := exec.Command("stty", "echo")
				restore.Stdin = os.Stdin
				_ = restore.Run()
				fmt.Fprintln(out)
			}()
		}
	}
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if err != nil && strings.TrimSpace(line) == "" {
		return "", errors.New("unexpected end of input")
	}
	return strings.TrimSpace(line), nil
}

func promptRetention(reader *bufio.Reader, out io.Writer) (int, error) {
	for {
		raw, err := promptString(reader, out, "Backup retention count", "7")
		if err != nil {
			return 0, err
		}
		count, parseErr := strconv.Atoi(strings.TrimSpace(raw))
		if parseErr == nil && count > 0 {
			return count, nil
		}
		fmt.Fprintln(out, "Enter a positive integer")
	}
}

func firewallPortsForMode(mode controlplaneinstall.TLSMode) []string {
	switch mode {
	case controlplaneinstall.ModeCaddyAuto, controlplaneinstall.ModeCaddyCert,
		controlplaneinstall.ModeGoAuto, controlplaneinstall.ModeGoCert:
		return []string{"80", "443"}
	case controlplaneinstall.ModeHTTP:
		return []string{"80"}
	default:
		return nil
	}
}

func ufwActive(ctx context.Context) bool {
	if _, err := exec.LookPath("ufw"); err != nil {
		return false
	}
	output, err := exec.CommandContext(ctx, "ufw", "status").CombinedOutput()
	return err == nil && strings.Contains(string(output), "Status: active")
}

func detectLocalIP() string {
	addresses, err := net.InterfaceAddrs()
	if err == nil {
		for _, address := range addresses {
			var ip net.IP
			switch value := address.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			if ip == nil || ip.IsLoopback() || ip.To4() == nil {
				continue
			}
			return ip.String()
		}
	}
	return "127.0.0.1"
}
