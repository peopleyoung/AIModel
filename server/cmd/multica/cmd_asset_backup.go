package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/assetbackup"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/spf13/cobra"
)

var assetCmd = &cobra.Command{Use: "asset", Short: "Manage workspace asset operations"}

func init() {
	backup := &cobra.Command{Use: "backup", Short: "Operator-only joint PostgreSQL and private asset backups"}
	assetCmd.AddCommand(backup)
	var output, executable string
	create := &cobra.Command{Use: "create", Short: "Create a consistent private backup in a new directory", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if err := requireAssetOperator(); err != nil {
			return err
		}
		if output == "" {
			return errors.New("--output must name a new private backup directory")
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 24*time.Hour)
		defer cancel()
		rawURL := os.Getenv("DATABASE_URL")
		if rawURL == "" {
			return errors.New("DATABASE_URL is required")
		}
		runner, err := assetDumpRunner(executable, rawURL)
		if err != nil {
			return err
		}
		pool, err := pgxpool.New(ctx, rawURL)
		if err != nil {
			return errors.New("invalid backup database configuration")
		}
		defer pool.Close()
		store, err := assetstore.FromEnv(ctx)
		if err != nil {
			return err
		}
		if store == nil {
			return errors.New("private asset storage is not configured")
		}
		defer store.Close()
		result, err := assetbackup.Create(ctx, pool, store, output, runner)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
	create.Flags().StringVar(&output, "output", "", "New private backup directory (must not exist)")
	create.Flags().StringVar(&executable, "pg-dump", "pg_dump", "PostgreSQL pg_dump executable")
	verify := &cobra.Command{Use: "verify <backup-directory>", Short: "Verify the dump, manifest and every saved object", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireAssetOperator(); err != nil {
			return err
		}
		result, err := assetbackup.Verify(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
	restore := &cobra.Command{Use: "restore-objects <backup-directory>", Short: "Restore verified objects to their original private storage identity", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireAssetOperator(); err != nil {
			return err
		}
		store, err := assetstore.FromEnv(cmd.Context())
		if err != nil {
			return err
		}
		if store == nil {
			return errors.New("private asset storage is not configured")
		}
		defer store.Close()
		result, err := assetbackup.RestoreObjects(cmd.Context(), store, args[0])
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
	backup.AddCommand(create, verify, restore)
}
func requireAssetOperator() error {
	if os.Getenv("MULTICA_TASK_ID") != "" || os.Getenv(cli.TaskConfigRootEnv) != "" || strings.HasPrefix(os.Getenv("MULTICA_TOKEN"), cli.TaskTokenPrefix) {
		return errors.New("asset backup commands must run outside an agent task, under an operator account")
	}
	return nil
}

// Credentials travel in the child environment, never in arguments, manifests
// or normal command output. No shell is involved in executing pg_dump.
func assetDumpRunner(binary, rawURL string) (assetbackup.Dump, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" || u.Fragment != "" {
		return nil, errors.New("backup requires a PostgreSQL DATABASE_URL")
	}
	password := ""
	if u.User != nil {
		password, _ = u.User.Password()
		u.User = url.User(u.User.Username())
	}
	for _, key := range []string{"password", "sslpassword"} {
		if u.Query().Has(key) {
			return nil, errors.New("put database password in URL user info, not query parameters")
		}
	}
	safeURL := u.String()
	return func(ctx context.Context, snapshot, destination string) error {
		command := exec.CommandContext(ctx, binary, "--format=custom", "--snapshot="+snapshot, "--file="+destination, "--dbname="+safeURL)
		for _, v := range os.Environ() {
			if !strings.HasPrefix(v, "PGPASSWORD=") {
				command.Env = append(command.Env, v)
			}
		}
		command.Env = append(command.Env, "PGPASSWORD="+password)
		stderr := &assetDumpStderr{}
		command.Stderr = stderr
		if err := command.Run(); err != nil {
			message := string(stderr.data)
			if password != "" {
				message = strings.ReplaceAll(message, password, "[redacted]")
			}
			if len(message) > 2000 {
				message = message[:2000]
			}
			return fmt.Errorf("PostgreSQL snapshot dump failed: %w: %s", err, strings.TrimSpace(message))
		}
		return nil
	}, nil
}

// Drain child stderr while retaining a bounded diagnostic, even if the child
// emits an unbounded error stream. Redaction happens before displaying it.
type assetDumpStderr struct{ data []byte }

func (b *assetDumpStderr) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := 8192 - len(b.data); remaining > 0 {
		b.data = append(b.data, p[:min(remaining, len(p))]...)
	}
	return n, nil
}
