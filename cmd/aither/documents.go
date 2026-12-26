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
	"github.com/watashi-00/aither-cli/internal/config"
)

// printRawJSON prints a service JSON response. With --json it is the
// machine-readable output as-is; otherwise it is indented the same
// way, because document and agent results are structured data with no
// honest one-line summary.
func printRawJSON(raw json.RawMessage) error {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	return printJSON(value)
}

func readJSONInput(path string) (json.RawMessage, error) {
	var raw []byte
	var err error
	if path == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("%s does not contain valid JSON", path)
	}
	return json.RawMessage(raw), nil
}

func documentsCmd(cfg *config.Config) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "documents",
		Short: "Index, delete, retrieve, and migrate service documents",
		Long: "documents calls the service document routes with the " +
			"data-scope token. Indexing and deletion write to the " +
			"configured VectorStore; retrieval and migration status " +
			"read from it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	var indexFile, indexOptions string
	indexCmd := &cobra.Command{
		Use:   "index --file documents.json",
		Short: "Index documents from a JSON file or stdin",
		Long: "index reads a JSON array of {id, text, metadata} " +
			"documents, or an object with a documents array, from " +
			"--file (- for stdin) and posts it to " +
			"/v1/documents/index. --options-json passes the route " +
			"options object, for example chunking.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if indexFile == "" {
				return fmt.Errorf("pass --file documents.json or --file - for stdin")
			}
			raw, err := readJSONInput(indexFile)
			if err != nil {
				return err
			}
			var documents json.RawMessage
			var array []json.RawMessage
			if err := json.Unmarshal(raw, &array); err == nil {
				documents = raw
			} else {
				var object struct {
					Documents json.RawMessage `json:"documents"`
				}
				if err := json.Unmarshal(raw, &object); err != nil ||
					len(object.Documents) == 0 {
					return fmt.Errorf(
						"%s must contain a documents array or an object with one",
						indexFile)
				}
				documents = object.Documents
			}
			payload := map[string]any{"documents": documents}
			if indexOptions != "" {
				if !json.Valid([]byte(indexOptions)) {
					return fmt.Errorf("--options-json must be valid JSON")
				}
				payload["options"] = json.RawMessage(indexOptions)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			result, err := newClient(cfg).PostJSON(
				ctx, "/v1/documents/index", "data", payload)
			if err != nil {
				return err
			}
			return printRawJSON(result)
		},
	}
	indexCmd.Flags().StringVar(&indexFile, "file", "",
		"JSON file with documents, or - for stdin")
	indexCmd.Flags().StringVar(&indexOptions, "options-json", "",
		"route options as JSON, for example chunking")

	deleteCmd := &cobra.Command{
		Use:   "delete ID...",
		Short: "Delete documents by ID",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), time.Minute)
			defer cancel()
			result, err := newClient(cfg).PostJSON(
				ctx, "/v1/documents/delete", "data",
				map[string]any{"ids": args})
			if err != nil {
				return err
			}
			return printRawJSON(result)
		},
	}

	var retrieveLimit int
	var retrieveFilter string
	var retrieveMinScore float64
	retrieveCmd := &cobra.Command{
		Use:   "retrieve QUERY",
		Short: "Retrieve documents matching a query",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			payload := map[string]any{
				"query": args[0],
				"limit": retrieveLimit,
			}
			if retrieveFilter != "" {
				if !json.Valid([]byte(retrieveFilter)) {
					return fmt.Errorf("--filter-json must be valid JSON")
				}
				payload["filter"] = json.RawMessage(retrieveFilter)
			}
			if cmd.Flags().Changed("min-score") {
				payload["min_score"] = retrieveMinScore
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), time.Minute)
			defer cancel()
			result, err := newClient(cfg).PostJSON(
				ctx, "/v1/retrieve", "data", payload)
			if err != nil {
				return err
			}
			return printRawJSON(result)
		},
	}
	retrieveCmd.Flags().IntVar(&retrieveLimit, "limit", 5,
		"maximum results, 1 to 100")
	retrieveCmd.Flags().StringVar(&retrieveFilter, "filter-json", "",
		"metadata equality filter as a JSON object")
	retrieveCmd.Flags().Float64Var(&retrieveMinScore, "min-score", 0,
		"minimum score in the store scale")

	migration := func(use, short, path string) *cobra.Command {
		var batchSize, dimensions int
		var model string
		c := &cobra.Command{
			Use:   use,
			Short: short,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				options := map[string]any{}
				if cmd.Flags().Changed("batch-size") {
					options["batch_size"] = batchSize
				}
				if model != "" {
					options["model"] = model
				}
				if cmd.Flags().Changed("dimensions") {
					options["dimensions"] = dimensions
				}
				ctx, cancel := context.WithTimeout(
					cmd.Context(), 5*time.Minute)
				defer cancel()
				result, err := newClient(cfg).PostJSON(
					ctx, path, "data",
					map[string]any{"options": options})
				if err != nil {
					return err
				}
				return printRawJSON(result)
			},
		}
		c.Flags().IntVar(&batchSize, "batch-size", 64,
			"documents per batch, at most 64")
		c.Flags().StringVar(&model, "model", "",
			"assert the embedding model")
		c.Flags().IntVar(&dimensions, "dimensions", 0,
			"assert the embedding dimensions")
		return c
	}

	var retentionSeconds, nowEpochSeconds int64
	pruneCmd := &cobra.Command{
		Use:   "prune-tombstones",
		Short: "Prune expired document tombstones",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			options := map[string]any{}
			if cmd.Flags().Changed("retention-seconds") {
				options["retention_seconds"] = retentionSeconds
			}
			if cmd.Flags().Changed("now-epoch-seconds") {
				options["now_epoch_seconds"] = nowEpochSeconds
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), time.Minute)
			defer cancel()
			result, err := newClient(cfg).PostJSON(
				ctx, "/v1/documents/prune-tombstones", "data",
				map[string]any{"options": options})
			if err != nil {
				return err
			}
			return printRawJSON(result)
		},
	}
	pruneCmd.Flags().Int64Var(&retentionSeconds, "retention-seconds", 0,
		"override the tombstone retention window")
	pruneCmd.Flags().Int64Var(&nowEpochSeconds, "now-epoch-seconds", 0,
		"pin the current time for the prune")

	cmd.AddCommand(
		indexCmd,
		deleteCmd,
		retrieveCmd,
		migration("embedding-index-status",
			"Report embedding index migration status",
			"/v1/documents/embedding-index-status"),
		migration("reindex",
			"Re-embed stale documents in place",
			"/v1/documents/reindex"),
		pruneCmd,
	)
	return cmd
}

func persistenceCmd(cfg *config.Config) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "persistence",
		Short: "Inspect and retry service persistence outboxes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show pending outbox counts (observe scope)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), time.Minute)
			defer cancel()
			result, err := newClient(cfg).GetScope(
				ctx, "/v1/persistence", "observe")
			if err != nil {
				return err
			}
			if result.StatusCode != 200 {
				return fmt.Errorf(
					"service returned HTTP %d", result.StatusCode)
			}
			return printRawJSON(result.Body)
		},
	}
	var force bool
	retryCmd := &cobra.Command{
		Use:   "retry",
		Short: "Retry pending outbox writes now (admin scope)",
		Long: "retry triggers one persistence retry pass on the " +
			"service instead of waiting for its retry interval. " +
			"It requires the admin-scope token (--admin-token or " +
			"AITHER_ADMIN_TOKEN), or the legacy full-access token.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			result, err := newClient(cfg).PostJSON(
				ctx, "/v1/persistence/retry", "admin",
				map[string]any{"force": force})
			if err != nil {
				return err
			}
			return printRawJSON(result)
		},
	}
	retryCmd.Flags().BoolVar(&force, "force", false,
		"retry before backoff is due")
	cmd.AddCommand(statusCmd, retryCmd)
	return cmd
}

func agentCmd(cfg *config.Config) *cobra.Command {
	var tools []string
	var maxSteps, maxToolCalls int
	var maxDurationMs int64
	cmd := &cobra.Command{
		Use:   "agent [prompt]",
		Short: "Run one stateless agent run on the service",
		Long: "agent posts one prompt to /v1/agent/run. Named tools " +
			"must be Lua tools the service operator registered and " +
			"allowlisted, and naming one requires the tools-scope " +
			"token (--tools-token or AITHER_TOOLS_TOKEN), or the " +
			"legacy full-access token. The result carries the stop " +
			"reason, step and tool counts, tool lifecycle events, " +
			"and the final response.",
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
			payload := map[string]any{
				"messages": []map[string]any{
					{"role": "user", "content": prompt},
				},
			}
			scope := "data"
			if len(tools) > 0 {
				payload["tools"] = tools
				scope = "tools"
			}
			if cmd.Flags().Changed("max-steps") {
				payload["max_steps"] = maxSteps
			}
			if cmd.Flags().Changed("max-tool-calls") {
				payload["max_tool_calls"] = maxToolCalls
			}
			if cmd.Flags().Changed("max-duration-ms") {
				payload["max_duration_ms"] = maxDurationMs
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
			defer cancel()
			result, err := newClient(cfg).PostJSON(
				ctx, "/v1/agent/run", scope, payload)
			if err != nil {
				return err
			}
			return printRawJSON(result)
		},
	}
	cmd.Flags().StringSliceVar(&tools, "tool", nil,
		"operator-allowlisted tool the run may execute (repeatable)")
	cmd.Flags().IntVar(&maxSteps, "max-steps", 8,
		"maximum provider steps, 1 to 32")
	cmd.Flags().IntVar(&maxToolCalls, "max-tool-calls", 8,
		"maximum tool executions, 0 to 64")
	cmd.Flags().Int64Var(&maxDurationMs, "max-duration-ms", 0,
		"run deadline in milliseconds")
	return cmd
}
