package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/spf13/cobra"
	"github.com/watashi-00/aither-cli/internal/config"
	"github.com/watashi-00/aither-cli/internal/extension"
	"github.com/watashi-00/aither-cli/internal/render"
)

func officialListCmd(cfg *config.Config) *cobra.Command {
	var official bool
	var dir, baseURL string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List installed extensions, or official ones with --official",
		Long: "list shows the extensions installed under --dir, checking " +
			"each manifest without executing it. With --official it " +
			"reads the index of the official extension repository " +
			"(watashi-00/aither-extensions) and lists the short names " +
			"that extension install accepts.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if official {
				ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
				defer cancel()
				index, err := extension.NewOfficialClient(baseURL).List(ctx)
				if err != nil {
					return err
				}
				if cfg.JSON {
					return printJSON(index)
				}
				if len(index.Entries) == 0 {
					fmt.Println("No official extensions in the index.")
					return nil
				}
				for _, entry := range index.Entries {
					fmt.Printf("%s %s · %s · Aither %s · compatibility %d\n",
						entry.Name, entry.Version, entry.Package,
						entry.AitherVersion, entry.Compatibility)
				}
				return nil
			}
			statuses, err := listInstalledExtensions(dir)
			if err != nil {
				return err
			}
			if cfg.JSON {
				return printJSON(map[string]any{"extensions": statuses})
			}
			if len(statuses) == 0 {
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
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&official, "official", false,
		"list the official extension index instead of installed extensions")
	cmd.Flags().StringVar(&dir, "dir", "extensions",
		"directory holding installed extensions")
	cmd.Flags().StringVar(&baseURL, "base-url", "",
		"official extension repository base URL (default from "+
			extension.OfficialBaseURLEnv+" or the official repository)")
	return cmd
}

func officialInstallCmd(cfg *config.Config) *cobra.Command {
	var dir, baseURL string
	var force bool
	cmd := &cobra.Command{
		Use:   "install NAME",
		Short: "Install an official extension by its short name",
		Long: "install resolves NAME in the official extension index " +
			"(watashi-00/aither-extensions), downloads every indexed " +
			"file, verifies each SHA-256 before installing, checks " +
			"the manifest without executing it, and only then moves " +
			"the extension into <dir>/<name>. A checksum mismatch or " +
			"an invalid manifest installs nothing. An existing " +
			"installation is refused unless --force is passed.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			result, err := extension.NewOfficialClient(baseURL).Install(ctx, args[0], dir, force)
			if err != nil {
				return err
			}
			if cfg.JSON {
				return printJSON(result)
			}
			fmt.Printf("Installed %s %s -> %s\n",
				result.Entry.Name, result.Entry.Version, result.Path)
			fmt.Printf("%s · Aither %s · compatibility %d · %d file(s), SHA-256 verified\n",
				result.Entry.Package, result.Entry.AitherVersion,
				result.Entry.Compatibility, len(result.Files))
			for _, warning := range result.Status.Warnings {
				fmt.Println(render.Warn("warning: ") + warning)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "extensions",
		"directory that receives <name>/")
	cmd.Flags().BoolVar(&force, "force", false,
		"replace an already installed extension")
	cmd.Flags().StringVar(&baseURL, "base-url", "",
		"official extension repository base URL (default from "+
			extension.OfficialBaseURLEnv+" or the official repository)")
	return cmd
}

// listInstalledExtensions checks every <dir>/*/manifest.lua without
// executing it. A missing directory lists as empty.
func listInstalledExtensions(dir string) ([]extension.Status, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*", "manifest.lua"))
	if err != nil {
		return nil, err
	}
	statuses := []extension.Status{}
	for _, match := range matches {
		status, err := extension.CheckPath(filepath.Dir(match), extension.CurrentCompatibility)
		if err != nil {
			fmt.Fprintln(os.Stderr, render.Warn("warning: ")+err.Error())
			continue
		}
		statuses = append(statuses, status)
	}
	sort.Slice(statuses, func(i, j int) bool {
		return statuses[i].Manifest.Name < statuses[j].Manifest.Name
	})
	return statuses, nil
}
