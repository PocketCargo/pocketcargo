package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/coremod"
	"github.com/spf13/cobra"
)

func newInitCommand(app core.App) *cobra.Command {
	var envFile string

	command := &cobra.Command{
		Use:          "init",
		Short:        "Interactive first-run setup for PocketCargo core",
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unexpected arguments: %v", args)
			}

			targetEnvFile := resolveCommandEnvFile(app, envFile)
			existing, err := loadEnvFile(targetEnvFile)
			if err != nil {
				return fmt.Errorf("load env file: %w", err)
			}

			reader := bufio.NewReader(command.InOrStdin())
			out := command.OutOrStdout()
			fmt.Fprintf(out, "PocketCargo init\n")
			fmt.Fprintf(out, "data dir: %s\n", app.DataDir())
			fmt.Fprintf(out, "env file: %s\n\n", targetEnvFile)

			envValues := cloneEnvMap(existing)
			configuredSuperuser := false
			configuredUser := false

			currentKey := firstNonEmpty(
				envValues["POCKETCARGO_MASTER_KEY"],
				envValues["POCKETCARGO_MASTER_KEY_FILE"],
				envValues["POCKETCARGO_TASK_PAYLOAD_ENCRYPTION_KEY"],
			)
			if currentKey == "" {
				generated, genErr := generateSecretHex(32)
				if genErr != nil {
					return fmt.Errorf("generate encryption key: %w", genErr)
				}
				useGenerated, promptErr := promptBool(reader, out, "Generate master encryption key now?", true)
				if promptErr != nil {
					return promptErr
				}
				if useGenerated {
					envValues["POCKETCARGO_MASTER_KEY"] = generated
				} else {
					customKey, askErr := promptRequiredString(reader, out, "POCKETCARGO_MASTER_KEY (hex or base64 32-byte key)", "")
					if askErr != nil {
						return askErr
					}
					envValues["POCKETCARGO_MASTER_KEY"] = customKey
				}
			}

			dnsMode, promptErr := promptChoice(reader, out, "DNS mode", []string{"none", "manual", "cloudflare"}, firstNonEmpty(envValues["POCKETCARGO_DNS_MODE"], "none"))
			if promptErr != nil {
				return promptErr
			}
			if dnsMode == "none" {
				delete(envValues, "POCKETCARGO_DNS_MODE")
			} else {
				envValues["POCKETCARGO_DNS_MODE"] = dnsMode
			}
			if dnsMode == "cloudflare" {
				token, askErr := promptRequiredString(reader, out, "Cloudflare API token", firstNonEmpty(envValues["CF_API_TOKEN"], envValues["CLOUDFLARE_API_TOKEN"]))
				if askErr != nil {
					return askErr
				}
				zoneID, zoneErr := promptString(reader, out, "Cloudflare zone id (optional if zone name is set)", envValues["CF_ZONE_ID"])
				if zoneErr != nil {
					return zoneErr
				}
				zoneName, zoneNameErr := promptString(reader, out, "Cloudflare zone name (optional if zone id is set)", envValues["CF_ZONE_NAME"])
				if zoneNameErr != nil {
					return zoneNameErr
				}
				if strings.TrimSpace(zoneID) == "" && strings.TrimSpace(zoneName) == "" {
					return errors.New("cloudflare dns setup requires zone id or zone name")
				}
				proxied, proxiedErr := promptBool(reader, out, "Cloudflare proxied?", !strings.EqualFold(strings.TrimSpace(envValues["CF_DNS_PROXIED"]), "false"))
				if proxiedErr != nil {
					return proxiedErr
				}
				ttl, ttlErr := promptString(reader, out, "Cloudflare DNS TTL", firstNonEmpty(envValues["CF_DNS_TTL"], "120"))
				if ttlErr != nil {
					return ttlErr
				}
				envValues["CF_API_TOKEN"] = token
				delete(envValues, "CLOUDFLARE_API_TOKEN")
				envValues["CF_ZONE_ID"] = strings.TrimSpace(zoneID)
				envValues["CF_ZONE_NAME"] = strings.TrimSpace(zoneName)
				if proxied {
					delete(envValues, "CF_DNS_PROXIED")
				} else {
					envValues["CF_DNS_PROXIED"] = "false"
				}
				envValues["CF_DNS_TTL"] = strings.TrimSpace(ttl)
			} else {
				clearDNSProviderEnv(envValues)
			}

			createSuperuser, askErr := promptBool(reader, out, "Create or update a superuser?", true)
			if askErr != nil {
				return askErr
			}
			createUser, userErr := promptBool(reader, out, "Create or update the core app user?", true)
			if userErr != nil {
				return userErr
			}

			sharedCreds := false
			if createSuperuser && createUser {
				shared, sharedErr := promptBool(reader, out, "Reuse the same email and password for superuser and app user?", true)
				if sharedErr != nil {
					return sharedErr
				}
				sharedCreds = shared
			}

			if createSuperuser {
				superEmail, superPassword, credErr := promptCredentials(reader, out, "superuser")
				if credErr != nil {
					return credErr
				}
				if err := coremod.SetupSuperuserRecord(app, superEmail, superPassword); err != nil {
					return err
				}
				configuredSuperuser = true

				if sharedCreds {
					userName, nameErr := promptString(reader, out, "Core user display name", "")
					if nameErr != nil {
						return nameErr
					}
					if err := coremod.SetupCoreUserRecord(app, superEmail, superPassword, strings.TrimSpace(userName)); err != nil {
						return err
					}
					configuredUser = true
					createUser = false
				}
			}

			if createUser {
				userEmail, userPassword, credErr := promptCredentials(reader, out, "core user")
				if credErr != nil {
					return credErr
				}
				userName, nameErr := promptString(reader, out, "Core user display name", "")
				if nameErr != nil {
					return nameErr
				}
				if err := coremod.SetupCoreUserRecord(app, userEmail, userPassword, strings.TrimSpace(userName)); err != nil {
					return err
				}
				configuredUser = true
			}

			if err := saveEnvFile(targetEnvFile, envValues); err != nil {
				return fmt.Errorf("save env file: %w", err)
			}

			fmt.Fprintln(out)
			fmt.Fprintln(out, "init completed")
			if !configuredSuperuser {
				fmt.Fprintln(out, "note: no superuser was configured")
			}
			if !configuredUser {
				fmt.Fprintln(out, "note: no local app user was configured; current frontend/cli login will not work until you add a users record or configure OAuth")
			}
			fmt.Fprintln(out, "note: OAuth provider setup is still managed separately through PocketBase settings/superuser flows")
			return nil
		},
	}

	command.Flags().StringVar(&envFile, "env-file", "", "path to PocketCargo env file (defaults to ./.env)")
	return command
}

func newDNSProviderCommand(app core.App) *cobra.Command {
	var envFile string

	root := &cobra.Command{
		Use:   "dns-provider",
		Short: "Persist DNS provider settings for PocketCargo core",
	}
	root.PersistentFlags().StringVar(&envFile, "env-file", "", "path to PocketCargo env file (defaults to ./.env)")

	none := &cobra.Command{
		Use:          "none",
		Short:        "Disable DNS automation",
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unexpected arguments: %v", args)
			}

			targetEnvFile := resolveCommandEnvFile(app, envFile)
			values, err := loadEnvFile(targetEnvFile)
			if err != nil {
				return err
			}
			delete(values, "POCKETCARGO_DNS_MODE")
			clearDNSProviderEnv(values)
			if err := saveEnvFile(targetEnvFile, values); err != nil {
				return err
			}
			fmt.Fprintf(command.OutOrStdout(), "dns automation disabled in %s\n", targetEnvFile)
			return nil
		},
	}

	manual := &cobra.Command{
		Use:          "manual",
		Short:        "Use manual DNS mode",
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unexpected arguments: %v", args)
			}

			targetEnvFile := resolveCommandEnvFile(app, envFile)
			values, err := loadEnvFile(targetEnvFile)
			if err != nil {
				return err
			}
			values["POCKETCARGO_DNS_MODE"] = "manual"
			clearDNSProviderEnv(values)
			if err := saveEnvFile(targetEnvFile, values); err != nil {
				return err
			}
			fmt.Fprintf(command.OutOrStdout(), "dns provider saved to %s\n", targetEnvFile)
			return nil
		},
	}

	var cfToken string
	var cfZoneID string
	var cfZoneName string
	var cfTTL int
	var cfProxied bool
	cloudflare := &cobra.Command{
		Use:          "cloudflare",
		Short:        "Use Cloudflare DNS mode",
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unexpected arguments: %v", args)
			}
			if strings.TrimSpace(cfToken) == "" {
				return errors.New("--token is required")
			}
			if strings.TrimSpace(cfZoneID) == "" && strings.TrimSpace(cfZoneName) == "" {
				return errors.New("--zone-id or --zone-name is required")
			}

			targetEnvFile := resolveCommandEnvFile(app, envFile)
			values, err := loadEnvFile(targetEnvFile)
			if err != nil {
				return err
			}
			values["POCKETCARGO_DNS_MODE"] = "cloudflare"
			values["CF_API_TOKEN"] = strings.TrimSpace(cfToken)
			delete(values, "CLOUDFLARE_API_TOKEN")
			values["CF_ZONE_ID"] = strings.TrimSpace(cfZoneID)
			values["CF_ZONE_NAME"] = strings.TrimSpace(cfZoneName)
			values["CF_DNS_TTL"] = strconv.Itoa(cfTTL)
			if cfProxied {
				delete(values, "CF_DNS_PROXIED")
			} else {
				values["CF_DNS_PROXIED"] = "false"
			}
			if err := saveEnvFile(targetEnvFile, values); err != nil {
				return err
			}
			fmt.Fprintf(command.OutOrStdout(), "dns provider saved to %s\n", targetEnvFile)
			return nil
		},
	}
	cloudflare.Flags().StringVar(&cfToken, "token", "", "Cloudflare API token")
	cloudflare.Flags().StringVar(&cfZoneID, "zone-id", "", "Cloudflare zone id")
	cloudflare.Flags().StringVar(&cfZoneName, "zone-name", "", "Cloudflare zone name")
	cloudflare.Flags().IntVar(&cfTTL, "ttl", 120, "Cloudflare DNS TTL")
	cloudflare.Flags().BoolVar(&cfProxied, "proxied", true, "Whether Cloudflare proxy is enabled")

	root.AddCommand(none, manual, cloudflare)
	return root
}

func promptCredentials(reader *bufio.Reader, out io.Writer, label string) (string, string, error) {
	email, err := promptRequiredString(reader, out, strings.Title(label)+" email", "")
	if err != nil {
		return "", "", err
	}
	password, passErr := promptRequiredString(reader, out, strings.Title(label)+" password", "")
	if passErr != nil {
		return "", "", passErr
	}
	return coremod.NormalizeEmail(email), strings.TrimSpace(password), nil
}

func promptRequiredString(reader *bufio.Reader, out io.Writer, label string, defaultValue string) (string, error) {
	for {
		value, err := promptString(reader, out, label, defaultValue)
		if err != nil {
			return "", err
		}
		value = strings.TrimSpace(value)
		if value != "" {
			return value, nil
		}
		fmt.Fprintf(out, "%s is required\n", label)
	}
}

func promptString(reader *bufio.Reader, out io.Writer, label string, defaultValue string) (string, error) {
	if defaultValue != "" {
		fmt.Fprintf(out, "%s [%s]: ", label, defaultValue)
	} else {
		fmt.Fprintf(out, "%s: ", label)
	}
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	trimmed := strings.TrimSpace(line)
	if err != nil && trimmed == "" {
		return "", fmt.Errorf("%s: unexpected end of input", label)
	}
	if trimmed == "" {
		return defaultValue, nil
	}
	return trimmed, nil
}

func promptBool(reader *bufio.Reader, out io.Writer, label string, defaultValue bool) (bool, error) {
	defaultText := "y/N"
	if defaultValue {
		defaultText = "Y/n"
	}
	for {
		fmt.Fprintf(out, "%s [%s]: ", label, defaultText)
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		trimmed := strings.TrimSpace(strings.ToLower(line))
		if trimmed == "" {
			if err != nil {
				return false, fmt.Errorf("%s: unexpected end of input", label)
			}
			return defaultValue, nil
		}
		switch trimmed {
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		fmt.Fprintln(out, "please answer yes or no")
	}
}

func promptChoice(reader *bufio.Reader, out io.Writer, label string, options []string, defaultValue string) (string, error) {
	normalizedDefault := strings.TrimSpace(strings.ToLower(defaultValue))
	validDefault := false
	for _, option := range options {
		if normalizedDefault == option {
			validDefault = true
			break
		}
	}
	for {
		if validDefault {
			fmt.Fprintf(out, "%s (%s) [%s]: ", label, strings.Join(options, "/"), normalizedDefault)
		} else {
			fmt.Fprintf(out, "%s (%s): ", label, strings.Join(options, "/"))
		}
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		trimmed := strings.TrimSpace(strings.ToLower(line))
		if trimmed == "" {
			if err != nil {
				return "", fmt.Errorf("%s: unexpected end of input", label)
			}
			if validDefault {
				return normalizedDefault, nil
			}
			fmt.Fprintf(out, "a value is required; choose one of: %s\n", strings.Join(options, ", "))
			continue
		}
		for _, option := range options {
			if trimmed == option {
				return trimmed, nil
			}
		}
		fmt.Fprintf(out, "unsupported value: %s\n", trimmed)
	}
}

func generateSecretHex(size int) (string, error) {
	if size <= 0 {
		return "", errors.New("secret size must be positive")
	}
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func clearDNSProviderEnv(values map[string]string) {
	delete(values, "CF_API_TOKEN")
	delete(values, "CLOUDFLARE_API_TOKEN")
	delete(values, "CF_ZONE_ID")
	delete(values, "CF_ZONE_NAME")
	delete(values, "CF_DNS_PROXIED")
	delete(values, "CF_DNS_TTL")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func cloneEnvMap(values map[string]string) map[string]string {
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}
