// Command aither is the Aither development CLI: pull request devkits,
// extensions, service observation and document routes, agent runs,
// and doctor checks. Local actions are explicit.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/watashi-00/aither-cli/internal/client"
	"github.com/watashi-00/aither-cli/internal/config"
	"github.com/watashi-00/aither-cli/internal/doctor"
	"github.com/watashi-00/aither-cli/internal/extension"
	"github.com/watashi-00/aither-cli/internal/render"
	"github.com/watashi-00/aither-cli/internal/scaffold"
	"github.com/watashi-00/aither-cli/internal/tui"
)

// version is set by goreleaser at release time.
var version = "dev"

func main() {
	if err := rootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func rootCmd() *cobra.Command {
	cfg := &config.Config{
		URL:          config.DefaultURL,
		Token:        config.TokenFromEnv(),
		ObserveToken: config.ScopedTokenFromEnv("OBSERVE"),
		ToolsToken:   config.ScopedTokenFromEnv("TOOLS"),
		AdminToken:   config.ScopedTokenFromEnv("ADMIN"),
	}
	root := &cobra.Command{
		Use:   "aither",
		Short: "Aither development CLI",
		Long: "aither is the development CLI for Aither: pull request " +
			"devkits from GitHub Packages, extension scaffolding and " +
			"compatibility checks, service observation, document " +
			"routes, agent runs, and doctor checks for git, gh, and " +
			"the service.\n\n" +
			"With no subcommand it opens on Devkits. Commands mirror " +
			"the tabs: devkit, extension, status, and doctor.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cfg.JSON || cfg.Plain {
				return runDevkitList(cmd, cfg, devkitFilterDefault())
			}
			return tui.Run(newClient(cfg), 2*time.Second, version, tui.TabDevkits)
		},
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			render.SetColorEnabled(!cfg.NoColor && !cfg.JSON)
		},
	}
	flags := root.PersistentFlags()
	flags.StringVar(&cfg.URL, "url", cfg.URL, "service base URL")
	flags.StringVar(&cfg.Token, "token", cfg.Token, "data-scope or legacy full-access bearer token (default from AITHER_TOKEN)")
	flags.StringVar(&cfg.ObserveToken, "observe-token", cfg.ObserveToken, "observe-scope bearer token (default from AITHER_OBSERVE_TOKEN)")
	flags.StringVar(&cfg.ToolsToken, "tools-token", cfg.ToolsToken, "tools-scope bearer token (default from AITHER_TOOLS_TOKEN)")
	flags.StringVar(&cfg.AdminToken, "admin-token", cfg.AdminToken, "admin-scope bearer token (default from AITHER_ADMIN_TOKEN)")
	flags.BoolVar(&cfg.Plain, "plain", false, "styled report without the dashboard")
	flags.BoolVar(&cfg.JSON, "json", false, "machine-readable JSON output")
	flags.BoolVar(&cfg.NoColor, "no-color", false, "disable ANSI color")

	root.AddCommand(devkitCmd(cfg), doctorCmd(cfg), statusCmd(cfg), chatCmd(cfg), agentCmd(cfg), documentsCmd(cfg), persistenceCmd(cfg), extensionCmd(cfg), versionCmd(cfg))
	return root
}

func newClient(cfg *config.Config) *client.Client {
	return client.NewWithTokens(cfg.URL, client.Tokens{
		Token:   cfg.Token,
		Observe: cfg.ObserveToken,
		Tools:   cfg.ToolsToken,
		Admin:   cfg.AdminToken,
	})
}

func printJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func doctorCmd(cfg *config.Config) *cobra.Command {
	var deep, openTUI bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check git, gh, service, providers, auth, and metrics",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if openTUI {
				if cfg.JSON || cfg.Plain {
					return fmt.Errorf("--tui cannot be combined with --json or --plain")
				}
				if deep {
					return fmt.Errorf("--deep runs the scriptable checks and cannot be combined with --tui")
				}
				return tui.Run(newClient(cfg), 2*time.Second, version, tui.TabDoctor)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			if !cfg.JSON {
				fmt.Println(render.Title("aither doctor") + "  " + render.Muted(cfg.URL))
			}
			var onCheck func(doctor.Check)
			if !cfg.JSON {
				onCheck = func(check doctor.Check) {
					fmt.Println(render.CheckLine(check))
				}
			}
			report := doctor.RunAll(ctx, newClient(cfg), deep, onCheck)
			if cfg.JSON {
				if err := printJSON(report); err != nil {
					return err
				}
			} else if report.OK {
				fmt.Println(render.Muted("all essential checks passed"))
			} else {
				fmt.Println(render.Muted("essential checks failed, see hints above"))
			}
			if !report.OK {
				return fmt.Errorf("doctor found essential failures")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&deep, "deep", false, "also run a minimal chat round trip")
	cmd.Flags().BoolVar(&openTUI, "tui", false, "open the Doctor tab")
	return cmd
}

func statusCmd(cfg *config.Config) *cobra.Command {
	var interval time.Duration
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Open Service with Overview, Metrics, and Chat",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c := newClient(cfg)
			if cfg.JSON || cfg.Plain {
				ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
				defer cancel()
				snapshot := tui.FetchSnapshot(ctx, c)
				if cfg.JSON {
					if err := printJSON(snapshot); err != nil {
						return err
					}
				} else {
					fmt.Print(render.SnapshotText(snapshot))
				}
				if snapshot.Error != "" {
					return fmt.Errorf("%s", snapshot.Error)
				}
				return nil
			}
			return tui.Run(c, interval, version, tui.TabService)
		},
	}
	cmd.Flags().DurationVar(&interval, "interval", 2*time.Second, "dashboard polling interval")
	return cmd
}

func chatCmd(cfg *config.Config) *cobra.Command {
	return &cobra.Command{
		Use:   "chat [prompt]",
		Short: "Send one prompt and stream the answer",
		Long: "chat sends a single prompt to /v1/chat/stream and prints " +
			"deltas as they arrive. The prompt comes from the argument or " +
			"stdin. This observes the stream; it does not configure the service.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			prompt := ""
			if len(args) == 1 {
				prompt = args[0]
			} else {
				raw, err := io.ReadAll(os.Stdin)
				if err != nil {
					return err
				}
				prompt = strings.TrimSpace(string(raw))
			}
			if prompt == "" {
				return fmt.Errorf("empty prompt: pass an argument or pipe stdin")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			var completed *client.ChatResponse
			var streamErr error
			err := newClient(cfg).ChatStream(ctx, prompt, func(event client.StreamEvent) {
				switch event.Type {
				case "delta":
					if !cfg.JSON {
						fmt.Print(event.Content)
					}
				case "completed":
					completed = event.Response
				case "error":
					streamErr = fmt.Errorf("%s: %s", event.ErrCode, event.ErrMsg)
				}
			})
			if err != nil {
				return err
			}
			if streamErr != nil {
				return streamErr
			}
			if completed == nil {
				return fmt.Errorf("stream ended without a completed event")
			}
			if cfg.JSON {
				return printJSON(completed)
			}
			fmt.Println()
			fmt.Println(render.Muted(fmt.Sprintf("model %s, finish %s", completed.Model, completed.FinishReason)))
			return nil
		},
	}
}

func extensionCmd(cfg *config.Config) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "extension",
		Short: "Scaffold, check, list, and install Aither extensions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cfg.JSON || cfg.Plain {
				return fmt.Errorf(
					"extension needs a subcommand with --json or --plain: scaffold, check, list, or install")
			}
			return tui.Run(newClient(cfg), 2*time.Second, version, tui.TabExtensions)
		},
	}
	options := scaffold.DefaultOptions()
	var name string
	scaffoldCmd := &cobra.Command{
		Use:   "scaffold PATH",
		Short: "Create the initial files of an extension",
		Long: "scaffold creates manifest.lua, init.lua, functions.lua, " +
			"a LuaRocks rockspec, and test_extension.lua in PATH, " +
			"creating PATH when needed. The manifest declares the extension " +
			"version, the Aither version it was created against, the " +
			"compatibility contract, and the functions module holding " +
			"the typed function declaration. It refuses to overwrite " +
			"any existing file and never contacts the service.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			directory := args[0]
			extensionName := name
			if extensionName == "" {
				extensionName = scaffold.NameFromPath(directory)
			}
			slug, err := scaffold.WriteWithOptions(directory, extensionName, options)
			if err != nil {
				return err
			}
			if cfg.JSON {
				return printJSON(map[string]any{
					"name":           "com.example." + slug,
					"path":           directory,
					"version":        options.Version,
					"aither_version": options.AitherVersion,
					"compatibility":  options.Compatibility,
					"functions":      "functions",
				})
			}
			fmt.Printf("Created extension scaffold for com.example.%s in %s\n", slug, directory)
			fmt.Printf("extension %s · Aither %s · compatibility %d\n",
				options.Version, options.AitherVersion, options.Compatibility)
			return nil
		},
	}
	scaffoldCmd.Flags().StringVar(&name, "name", "", "extension name (default: directory name)")
	scaffoldCmd.Flags().StringVar(&options.Version, "version", options.Version, "extension version")
	scaffoldCmd.Flags().StringVar(&options.AitherVersion, "aither-version", options.AitherVersion,
		"Aither version the extension was created or updated against")
	scaffoldCmd.Flags().IntVar(&options.Compatibility, "compatibility", options.Compatibility,
		"extension compatibility contract")

	runtimeCompatibility := extension.CurrentCompatibility
	checkCmd := &cobra.Command{
		Use:   "check [PATH]",
		Short: "Check an extension manifest without executing it",
		Long: "check reads manifest.lua as data and compares its declared " +
			"compatibility with the runtime contract. The typed function " +
			"declaration is parsed and validated without executing it, " +
			"and declared dependencies are reported. A deprecated " +
			"extension still loads and exits successfully; only an " +
			"invalid manifest, an invalid function declaration, or a " +
			"future compatibility contract fails.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "."
			if len(args) == 1 {
				path = args[0]
			}
			status, err := extension.CheckPath(path, runtimeCompatibility)
			if err != nil {
				return err
			}
			if cfg.JSON {
				if err := printJSON(status); err != nil {
					return err
				}
			} else {
				state := "current"
				if status.Deprecated {
					state = "deprecated, still supported"
				}
				if !status.Supported {
					state = "unsupported"
				}
				fmt.Printf("%s %s\n", status.Manifest.Name, status.Manifest.Version)
				fmt.Printf("Aither %s · compatibility %d · runtime compatibility %d · %s\n",
					status.Manifest.AitherVersion, status.Manifest.Compatibility,
					status.RuntimeCompatibility, state)
				for _, warning := range status.Warnings {
					fmt.Println(render.Warn("warning: ") + warning)
				}
				if len(status.Manifest.Requires) > 0 {
					fmt.Println("Requires:")
					for _, requirement := range status.Manifest.Requires {
						fmt.Printf("  %s\n", requirement.String())
					}
				}
				printDeclaredFunctions(status, "")
			}
			if !status.Supported {
				return fmt.Errorf("extension declares an unsupported compatibility contract")
			}
			return nil
		},
	}
	checkCmd.Flags().IntVar(&runtimeCompatibility, "runtime-compatibility", runtimeCompatibility,
		"runtime compatibility contract to check against")
	cmd.AddCommand(scaffoldCmd, checkCmd, officialListCmd(cfg), officialInstallCmd(cfg))
	return cmd
}

func versionCmd(cfg *config.Config) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the CLI version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cfg.JSON {
				return printJSON(map[string]any{"version": version})
			}
			fmt.Println("aither " + version)
			return nil
		},
	}
}
