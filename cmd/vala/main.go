// Command vala is a Telegram bot that finds and downloads films and shows
// through arr-mcp.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/config"
	"github.com/t0mer/vala/internal/health"
	"github.com/t0mer/vala/internal/intent"
	"github.com/t0mer/vala/internal/logx"
	"github.com/t0mer/vala/internal/request"
	"github.com/t0mer/vala/internal/store"
	"github.com/t0mer/vala/internal/telegram"
)

// Set at build time.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := newRoot(os.Stdout).ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "vala:", err)
		stop()
		os.Exit(1)
	}
}

func newRoot(out io.Writer) *cobra.Command {
	var envFile string
	root := &cobra.Command{
		Use:           "vala",
		Short:         "Telegram bot that finds and downloads films and shows through arr-mcp",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(out)
	root.PersistentFlags().StringVar(&envFile, "env-file", "", "read settings from this file (default ./.env when present)")

	root.AddCommand(
		&cobra.Command{
			Use:   "serve",
			Short: "Run the bot",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return serve(cmd.Context(), envFile, out)
			},
		},
		&cobra.Command{
			Use:   "check",
			Short: "Validate the settings and the connection to arr-mcp",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return check(cmd.Context(), envFile, out)
			},
		},
		&cobra.Command{
			Use:   "healthcheck",
			Short: "Fail when the bot has not polled Telegram recently",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				env, _, err := config.Environment(envFile, os.Environ())
				if err != nil {
					return err
				}
				dir := env["DATA_DIR"]
				if dir == "" {
					dir = "./data"
				}
				return health.Check(dir)
			},
		},
		&cobra.Command{
			Use:   "version",
			Short: "Print the version",
			Args:  cobra.NoArgs,
			Run: func(*cobra.Command, []string) {
				fmt.Fprintf(out, "vala %s (commit %s, built %s)\n", version, commit, date)
			},
		},
	)
	return root
}

// load reads the settings and returns the env file that was used.
func load(envFile string) (*config.Config, string, error) {
	env, file, err := config.Environment(envFile, os.Environ())
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.Load(env)
	if err != nil {
		return nil, "", fmt.Errorf("invalid settings:\n%w", err)
	}
	return cfg, file, nil
}

func check(ctx context.Context, envFile string, out io.Writer) error {
	cfg, file, err := load(envFile)
	if err != nil {
		return err
	}
	if warning := permissionWarning(file); warning != "" {
		fmt.Fprintln(out, "warning:", warning)
	}
	if err := prepareDataDir(cfg.DataDir); err != nil {
		return err
	}
	fmt.Fprintln(out, "settings: ok")

	media := arr.New(cfg.ArrURL, cfg.ArrToken.Reveal())
	defer func() { _ = media.Close() }()
	if err := media.Ping(ctx); err != nil {
		return fmt.Errorf("arr-mcp: %w", err)
	}
	fmt.Fprintln(out, "arr-mcp: ok")

	verifier := request.NewService(cfg, nil, request.Catalog{Arr: media}, slog.New(slog.DiscardHandler))
	problems, err := verifier.Verify(ctx)
	if err != nil {
		return fmt.Errorf("checking labels, profiles and folders: %w", err)
	}
	for _, p := range problems {
		fmt.Fprintln(out, "problem:", p)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d problems with labels, profiles or folders", len(problems))
	}
	fmt.Fprintln(out, "labels, profiles and folders: ok")
	return nil
}

func serve(ctx context.Context, envFile string, out io.Writer) error {
	cfg, file, err := load(envFile)
	if err != nil {
		return err
	}
	log := logx.New(out, cfg.LogLevel,
		cfg.TelegramToken.Reveal(), cfg.ArrToken.Reveal(), cfg.AnthropicKey.Reveal())
	slog.SetDefault(log)

	if warning := permissionWarning(file); warning != "" {
		log.Warn(warning)
	}
	if err := prepareDataDir(cfg.DataDir); err != nil {
		return err
	}
	log.Info("starting", "version", version, "commit", commit)

	db, err := store.Open(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	media := arr.New(cfg.ArrURL, cfg.ArrToken.Reveal())
	defer func() { _ = media.Close() }()

	requests := request.NewService(cfg, db, request.Catalog{Arr: media}, log)
	err = telegram.New(telegram.Options{Intents: intent.New(cfg.AnthropicKey.Reveal(), cfg.AnthropicModel), Config: cfg, Log: log, Requests: requests}).Run(ctx)
	if err != nil {
		log.Error("stopped", "error", err)
		return fmt.Errorf("running the bot: see the log")
	}
	log.Info("stopped")
	return nil
}

func prepareDataDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("DATA_DIR: creating %s: %w", dir, err)
	}
	probe, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return fmt.Errorf("DATA_DIR: %s is not writable: %w", dir, err)
	}
	name := probe.Name()
	if err := probe.Close(); err != nil {
		return fmt.Errorf("DATA_DIR: %w", err)
	}
	return os.Remove(name)
}

// permissionWarning reports an env file that other users can read. Windows file
// modes do not say who can read a file, so only Linux is checked.
func permissionWarning(path string) string {
	if path == "" || runtime.GOOS != "linux" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0o044 == 0 {
		return ""
	}
	return fmt.Sprintf("%s holds secrets and other users can read it; run: chmod 600 %s", path, path)
}
