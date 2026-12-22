package coremod

import (
	"bufio"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/pocketbase/pocketbase/core"
	"github.com/spf13/cobra"
)

// NewSetupUserCommand returns the `setup-user` command that creates or
// updates the single PocketCargo app user offline — it writes straight
// to the data dir without a running server. Editions composed on top of
// core (e.g. pocketcargo-pro) get this automatically via Run; a
// standalone main can attach it directly.
func NewSetupUserCommand(app core.App) *cobra.Command {
	var email string
	var password string
	var passwordStdin bool
	var name string

	command := &cobra.Command{
		Use:          "setup-user",
		Short:        "Create or update the single PocketCargo app user",
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unexpected arguments: %v", args)
			}

			email = NormalizeEmail(email)
			name = strings.TrimSpace(name)
			if passwordStdin {
				if strings.TrimSpace(password) != "" {
					return errors.New("setup-user accepts either --password or --password-stdin, not both")
				}
				var err error
				password, err = readPasswordStdin(command.InOrStdin())
				if err != nil {
					return fmt.Errorf("read password from stdin: %w", err)
				}
			}
			password = strings.TrimSpace(password)
			if email == "" || password == "" {
				return errors.New("setup-user requires --email and --password or --password-stdin")
			}

			if err := SetupCoreUserRecord(app, email, password, name); err != nil {
				return err
			}

			fmt.Fprintf(command.OutOrStdout(), "core user is ready: %s\n", email)
			return nil
		},
	}

	command.Flags().StringVar(&email, "email", "", "app user email")
	command.Flags().StringVar(&password, "password", "", "app user password")
	command.Flags().BoolVar(&passwordStdin, "password-stdin", false, "read app user password from stdin")
	command.Flags().StringVar(&name, "name", "", "app user display name")
	return command
}

// NewSetupSuperuserCommand returns the `setup-superuser` command that
// creates or updates the PocketBase superuser used by PocketCargo.
func NewSetupSuperuserCommand(app core.App) *cobra.Command {
	var email string
	var password string
	var passwordStdin bool

	command := &cobra.Command{
		Use:          "setup-superuser",
		Short:        "Create or update the PocketBase superuser used by PocketCargo",
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unexpected arguments: %v", args)
			}

			email = NormalizeEmail(email)
			if passwordStdin {
				if strings.TrimSpace(password) != "" {
					return errors.New("setup-superuser accepts either --password or --password-stdin, not both")
				}
				var err error
				password, err = readPasswordStdin(command.InOrStdin())
				if err != nil {
					return fmt.Errorf("read password from stdin: %w", err)
				}
			}
			password = strings.TrimSpace(password)
			if email == "" || password == "" {
				return errors.New("setup-superuser requires --email and --password or --password-stdin")
			}

			if err := SetupSuperuserRecord(app, email, password); err != nil {
				return err
			}

			fmt.Fprintf(command.OutOrStdout(), "superuser is ready: %s\n", email)
			return nil
		},
	}

	command.Flags().StringVar(&email, "email", "", "superuser email")
	command.Flags().StringVar(&password, "password", "", "superuser password")
	command.Flags().BoolVar(&passwordStdin, "password-stdin", false, "read superuser password from stdin")
	return command
}

func readPasswordStdin(reader io.Reader) (string, error) {
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// SetupSuperuserRecord creates or updates the PocketBase superuser with
// the given credentials, marking it verified.
func SetupSuperuserRecord(app core.App, email string, password string) error {
	superusersCol, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		return fmt.Errorf("find superusers collection: %w", err)
	}

	record, err := app.FindAuthRecordByEmail(superusersCol, email)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("find existing superuser: %w", err)
		}
		record = core.NewRecord(superusersCol)
	}

	record.SetEmail(email)
	record.SetPassword(password)
	record.SetVerified(true)
	if err := app.Save(record); err != nil {
		return fmt.Errorf("save superuser: %w", err)
	}
	return nil
}

// SetupCoreUserRecord creates or updates the single PocketCargo app user.
// When no user matches the email it reuses the existing single user (if
// any) so re-running setup-user rotates credentials rather than tripping
// the single-user invariant.
func SetupCoreUserRecord(app core.App, email string, password string, name string) error {
	usersCol, err := app.FindCachedCollectionByNameOrId("users")
	if err != nil {
		return fmt.Errorf("find users collection: %w", err)
	}

	record, err := app.FindAuthRecordByEmail(usersCol, email)
	switch {
	case err == nil:
	case errors.Is(err, sql.ErrNoRows):
		record, err = pickSingleCoreUserForSetup(app, usersCol)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("find user by email: %w", err)
	}

	record.SetEmail(email)
	record.SetPassword(password)
	record.SetVerified(true)
	if name != "" {
		record.Set("name", name)
	}
	if err := app.Save(record); err != nil {
		return fmt.Errorf("save core user: %w", err)
	}
	return nil
}

func pickSingleCoreUserForSetup(app core.App, usersCol *core.Collection) (*core.Record, error) {
	count, err := app.CountRecords(usersCol)
	if err != nil {
		return nil, fmt.Errorf("count users: %w", err)
	}

	switch count {
	case 0:
		return core.NewRecord(usersCol), nil
	case 1:
		record, err := app.FindFirstRecordByFilter(usersCol, "id != ''")
		if err != nil {
			return nil, fmt.Errorf("load existing single user: %w", err)
		}
		return record, nil
	default:
		return nil, fmt.Errorf("found %d users in data dir; core expects a single user. clean data or keep one user before setup-user", count)
	}
}

// NormalizeEmail lowercases and trims an email so lookups and stored
// values stay consistent.
func NormalizeEmail(value string) string {
	return strings.TrimSpace(strings.ToLower(value))
}
