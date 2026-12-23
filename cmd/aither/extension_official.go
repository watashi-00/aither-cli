package main

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"time"

	"github.com/spf13/cobra"
	"github.com/watashi-00/aither-cli/internal/config"
	"github.com/watashi-00/aither-cli/internal/extension"
	"github.com/watashi-00/aither-cli/internal/render"
)

// officialBaseFlags are the configurable GitHub endpoints behind
// official extension discovery. They exist for tests and mirrors;
// the defaults are the GitHub API and codeload.
type officialBaseFlags struct {
	apiBaseURL      string
	codeloadBaseURL string
}

func (flags *officialBaseFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&flags.apiBaseURL, "api-base-url", "",
		"GitHub API base URL (default from "+
			extension.OfficialAPIBaseURLEnv+" or "+extension.DefaultOfficialAPIBaseURL+")")
	cmd.Flags().StringVar(&flags.codeloadBaseURL, "codeload-base-url", "",
		"codeload base URL for development snapshots (default from "+
			extension.OfficialCodeloadBaseURLEnv+" or "+extension.DefaultOfficialCodeloadBaseURL+")")
}

func (flags *officialBaseFlags) client() *extension.OfficialClient {
	return extension.NewOfficialClient(flags.apiBaseURL, flags.codeloadBaseURL)
}

func officialListCmd(cfg *config.Config) *cobra.Command {
	var official bool
	var dir string
	var bases officialBaseFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List installed extensions, or official ones with --official",
		Long: "list shows the extensions installed under --dir, checking " +
			"each manifest and typed function declaration without " +
			"executing them. With --official it " +
			"discovers the extensions of the official repository " +
			"(watashi-00/aither-extensions) from GitHub itself: the " +
			"highest release per name, plus directories on main that " +
			"hold a manifest.lua and have no release yet. There is " +
			"no committed index to read.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if official && cmd.Flags().Changed("dir") {
				return fmt.Errorf("--dir only applies to installed extensions; it has no effect with --official")
			}
			if !official && (cmd.Flags().Changed("api-base-url") ||
				cmd.Flags().Changed("codeload-base-url")) {
				return fmt.Errorf("--api-base-url and --codeload-base-url only apply with --official")
			}
			if official {
				ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
				defer cancel()
				entries, err := bases.client().List(ctx)
				if err != nil {
					return err
				}
				if cfg.JSON {
					return printJSON(map[string]any{"extensions": entries})
				}
				if len(entries) == 0 {
					fmt.Println("No official extensions found.")
					return nil
				}
				for _, entry := range entries {
					if entry.Error != "" {
						fmt.Printf("%s · %s · invalid manifest: %s\n", entry.Name, entry.Source, entry.Error)
					} else if entry.Source == "release" {
						fmt.Printf("%s %s · release %s\n", entry.Name, entry.Version, entry.Tag)
					} else if entry.Version != "" {
						fmt.Printf("%s %s · dev (main, no release yet)\n", entry.Name, entry.Version)
					} else {
						fmt.Printf("%s · dev (main, no release yet)\n", entry.Name)
					}
				}
				return nil
			}
			statuses, invalid, err := listInstalledExtensions(dir)
			if err != nil {
				return err
			}
			if cfg.JSON {
				payload := map[string]any{"extensions": statuses}
				if len(invalid) > 0 {
					payload["errors"] = invalid
				}
				if err := printJSON(payload); err != nil {
					return err
				}
				if len(invalid) > 0 {
					return fmt.Errorf("%d installed extension(s) are invalid", len(invalid))
				}
				return nil
			}
			for _, message := range invalid {
				fmt.Println(render.Warn("warning: ") + message)
			}
			if len(statuses) == 0 && len(invalid) == 0 {
				fmt.Printf("No extensions installed in %s. "+
					"See aither extension list --official.\n", dir)
				return nil
			}
			for _, status := range statuses {
				state := "current"
				if status.Deprecated {
					state = "deprecated, still supported"
				}
				if !status.Supported {
					state = "unsupported"
				}
				fmt.Printf("%s %s · Aither %s · compatibility %d · %s\n",
					status.Manifest.Name, status.Manifest.Version,
					status.Manifest.AitherVersion, status.Manifest.Compatibility, state)
				printDeclaredFunctions(status, "  ")
			}
			if len(invalid) > 0 {
				return fmt.Errorf("%d installed extension(s) are invalid", len(invalid))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&official, "official", false,
		"list official extensions from GitHub instead of installed extensions")
	cmd.Flags().StringVar(&dir, "dir", "extensions",
		"directory holding installed extensions")
	bases.register(cmd)
	return cmd
}

func officialInstallCmd(cfg *config.Config) *cobra.Command {
	var dir string
	var force bool
	var bases officialBaseFlags
	cmd := &cobra.Command{
		Use:   "install NAME",
		Short: "Install an official extension by its short name",
		Long: "install resolves NAME in the official extension repository " +
			"(watashi-00/aither-extensions) through the GitHub API. " +
			"When a release <name>-v<version> exists, it downloads the " +
			"highest version's <name>-<version>.tar.gz asset, verifies " +
			"it against the .sha256 sidecar asset, extracts it with " +
			"traversal and link checks, and validates the manifest " +
			"without executing it before moving anything into " +
			"<dir>/<name>. When no release exists yet, it installs a " +
			"development snapshot: the <name>/ directory of main at " +
			"its current head commit, downloaded as the codeload " +
			"archive of that exact commit, and reports the commit. " +
			"Dependencies declared in the manifest requires list " +
			"resolve recursively from the same official repository " +
			"and install before the extension that requires them; " +
			"a dependency already installed at a satisfying version " +
			"is kept. A checksum mismatch, an invalid manifest, or a " +
			"missing, incompatible, or cyclic dependency installs " +
			"nothing. An existing installation is refused unless " +
			"--force is passed.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			result, err := bases.client().Install(ctx, args[0], dir, force)
			if err != nil {
				return err
			}
			if cfg.JSON {
				return printJSON(result)
			}
			fmt.Printf("Installed %s %s -> %s\n", result.Name, result.Version, result.Path)
			if result.Source == "release" {
				fmt.Printf("release %s · SHA-256 verified · %d file(s)\n",
					result.Tag, len(result.Files))
			} else {
				fmt.Printf("dev snapshot of main at commit %s (no release yet) · %d file(s)\n",
					result.Commit, len(result.Files))
			}
			fmt.Printf("%s · Aither %s · compatibility %d\n",
				result.Status.Manifest.Name, result.Status.Manifest.AitherVersion,
				result.Status.Manifest.Compatibility)
			for _, warning := range result.Status.Warnings {
				fmt.Println(render.Warn("warning: ") + warning)
			}
			if len(result.Dependencies) > 0 {
				fmt.Println("Dependencies:")
				for _, dependency := range result.Dependencies {
					state := "installed"
					if dependency.AlreadyInstalled {
						state = "already installed"
					} else if dependency.Source == "dev" {
						state = "installed from main at commit " + dependency.Commit
					}
					fmt.Printf("  %s %s · %s · %s\n",
						dependency.Name, dependency.Version, state, dependency.Path)
					for _, warning := range dependency.Status.Warnings {
						fmt.Println("  " + render.Warn("warning: ") + warning)
					}
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "extensions",
		"directory that receives <name>/")
	cmd.Flags().BoolVar(&force, "force", false,
		"replace an already installed extension")
	bases.register(cmd)
	return cmd
}

// listInstalledExtensions checks every <dir>/*/manifest.lua without
// executing it. A missing directory lists as empty. Invalid
// installations are reported beside the valid ones instead of being
// silently omitted.
func listInstalledExtensions(dir string) ([]extension.Status, []string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*", "manifest.lua"))
	if err != nil {
		return nil, nil, err
	}
	statuses := []extension.Status{}
	invalid := []string{}
	for _, match := range matches {
		status, err := extension.CheckPath(filepath.Dir(match), extension.CurrentCompatibility)
		if err != nil {
			invalid = append(invalid, fmt.Sprintf("%s: %v", filepath.Dir(match), err))
			continue
		}
		statuses = append(statuses, status)
	}
	sort.Slice(statuses, func(i, j int) bool {
		return statuses[i].Manifest.Name < statuses[j].Manifest.Name
	})
	sort.Strings(invalid)
	return statuses, invalid, nil
}

// printDeclaredFunctions reports the typed functions an extension
// declared, one signature per line with its description when it
// has one. Nothing is printed for an extension without a
// declaration.
func printDeclaredFunctions(status extension.Status, indent string) {
	if len(status.Functions) == 0 {
		return
	}
	fmt.Println(indent + "Functions:")
	for _, function := range status.Functions {
		fmt.Printf("%s  %s\n", indent, function.Signature())
		if function.Description != "" {
			fmt.Printf("%s      %s\n", indent, function.Description)
		}
	}
}
