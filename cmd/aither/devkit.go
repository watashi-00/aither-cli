package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/watashi-00/aither-cli/internal/config"
	"github.com/watashi-00/aither-cli/internal/devkit"
	"github.com/watashi-00/aither-cli/internal/render"
	"github.com/watashi-00/aither-cli/internal/tui"
)

func devkitFilterDefault() devkit.Filter {
	return devkit.Filter{State: "all", Limit: 50}
}

func runDevkitList(cmd *cobra.Command, cfg *config.Config, filter devkit.Filter) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
	defer cancel()
	result, err := devkit.NewClient().List(ctx, filter)
	if err != nil {
		return err
	}
	if cfg.JSON {
		return printJSON(result)
	}
	printDevkitEntries(result)
	return nil
}

func devkitCmd(cfg *config.Config) *cobra.Command {
	filter := devkitFilterDefault()
	cmd := &cobra.Command{
		Use:   "devkit",
		Short: "List and download pull request devkits from GitHub Packages",
		Long: "devkit opens the Devkits tab. Subcommands list and " +
			"download Aither development kits published to GitHub " +
			"Packages for pull requests. Every version names its pull " +
			"request and commit. Downloads verify checksum and embedded " +
			"metadata before installing anything.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cfg.JSON || cfg.Plain {
				return runDevkitList(cmd, cfg, filter)
			}
			return tui.Run(newClient(cfg), 2*time.Second, version, tui.TabDevkits)
		},
	}
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List recent pull request devkits",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDevkitList(cmd, cfg, filter)
		},
	}
	addDevkitFilterFlags(listCmd, &filter)

	downloadFilter := devkit.Filter{State: "all"}
	var directory string
	var all, force bool
	downloadCmd := &cobra.Command{
		Use:   "download [ID...]",
		Short: "Download one devkit, several, or all for a pull request",
		Long: "download selects the newest matching version of each " +
			"requested devkit. Pass devkit ids such as js-linux-x64 or " +
			"java, or --all for every published devkit. Select with " +
			"--pr and optionally --version. Pull request devkits are " +
			"unmerged code; the author, commit, and verified checksum " +
			"are printed and recorded next to the artifact.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if downloadFilter.PR == 0 && downloadFilter.Version == "" {
				return fmt.Errorf("select a pull request with --pr or a version with --version")
			}
			if !all && len(args) == 0 {
				return fmt.Errorf("pass one or more devkit ids, or --all")
			}
			if all && len(args) > 0 {
				return fmt.Errorf("pass devkit ids or --all, not both")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
			defer cancel()
			client := devkit.NewClient()
			result, err := client.List(ctx, downloadFilter)
			if err != nil {
				return err
			}
			ids := args
			if all {
				ids = nil
			}
			selected, err := devkit.SelectLatest(result.Entries, ids)
			if err != nil {
				return err
			}
			if !cfg.JSON {
				for _, entry := range selected {
					fmt.Printf("%s %s · PR #%d by %s · commit %s\n",
						entry.ID, entry.Version, entry.PRNumber, entry.Author, entry.Commit)
				}
				fmt.Println(render.Warn("warning: ") +
					"pull request devkits contain unmerged code")
			}
			downloads, err := client.DownloadMany(ctx, selected, directory, force)
			if cfg.JSON && len(downloads) > 0 {
				_ = printJSON(downloads)
			}
			if err != nil {
				return err
			}
			if cfg.JSON {
				return nil
			}
			for _, download := range downloads {
				fmt.Printf("%s -> %s\n", download.Entry.ID, download.Path)
				fmt.Printf("sha256 %s\n", download.ChecksumSHA256)
			}
			return nil
		},
	}
	addDevkitSelectionFlags(downloadCmd, &downloadFilter)
	downloadCmd.Flags().StringVar(&directory, "dir", ".aither/devkits",
		"directory that receives pr-<number>/<version>/<id>")
	downloadCmd.Flags().BoolVar(&all, "all", false, "download every published devkit in the selection")
	downloadCmd.Flags().BoolVar(&force, "force", false, "replace an already downloaded artifact")

	retentionFilter := devkit.Filter{State: "all"}
	retentionCmd := &cobra.Command{
		Use:   "retention",
		Short: "Show devkit versions the retention policy would delete",
		Long: "retention is a dry run. It keeps the newest build per " +
			"devkit for open pull requests, marks superseded builds " +
			"after 7 days, and marks the last build of a closed or " +
			"merged pull request after 14 days. It never deletes.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
			defer cancel()
			result, err := devkit.NewClient().List(ctx, retentionFilter)
			if err != nil {
				return err
			}
			candidates := devkit.RetentionPlan(result.Entries, time.Now())
			if cfg.JSON {
				return printJSON(map[string]any{
					"candidates": candidates,
					"warnings":   result.Warnings,
				})
			}
			if len(candidates) == 0 {
				fmt.Println("No devkit versions match the retention policy.")
			}
			for _, candidate := range candidates {
				fmt.Printf("%s %s · PR #%d · %s\n",
					candidate.Entry.ID, candidate.Entry.Version,
					candidate.Entry.PRNumber, candidate.Reason)
			}
			for _, warning := range result.Warnings {
				fmt.Println(render.Warn("warning: ") + warning)
			}
			return nil
		},
	}

	cmd.AddCommand(listCmd, downloadCmd, retentionCmd)
	return cmd
}

func addDevkitSelectionFlags(cmd *cobra.Command, filter *devkit.Filter) {
	cmd.Flags().IntVar(&filter.PR, "pr", 0, "only this pull request number")
	cmd.Flags().StringVar(&filter.Version, "version", "",
		"only versions containing this text, such as 0.7.0 or pr.270")
}

func addDevkitFilterFlags(cmd *cobra.Command, filter *devkit.Filter) {
	cmd.Flags().IntVar(&filter.PR, "pr", 0, "only this pull request number")
	cmd.Flags().StringVar(&filter.Version, "version", "",
		"only versions containing this text, such as 0.7.0 or pr.270")
	cmd.Flags().StringVar(&filter.Query, "query", "",
		"only entries matching this title, author, id, or commit text")
	cmd.Flags().StringVar(&filter.State, "state", filter.State,
		"pull request state: open, closed, or all")
	cmd.Flags().IntVar(&filter.Limit, "limit", filter.Limit, "maximum entries to show")
}

func printDevkitEntries(result devkit.Result) {
	if len(result.Entries) == 0 {
		fmt.Println("No pull request devkits are published yet.")
	} else {
		writer := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(writer, "PR\tAUTHOR\tDEVKIT\tVERSION\tCOMMIT\tSTATE")
		for _, entry := range result.Entries {
			state := entry.PRState
			if entry.Current {
				state += " current"
			}
			fmt.Fprintf(writer, "#%d\t%s\t%s\t%s\t%s\t%s\n",
				entry.PRNumber, entry.Author, entry.ID, entry.Version,
				entry.Commit, strings.TrimSpace(state))
		}
		_ = writer.Flush()
	}
	for _, warning := range result.Warnings {
		fmt.Println(render.Warn("warning: ") + warning)
	}
}
