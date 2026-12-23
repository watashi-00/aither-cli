package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/watashi-00/aither-cli/internal/config"
	"github.com/watashi-00/aither-cli/internal/render"
)

// An offline service must fail the scriptable status modes. Plain
// already returned the snapshot error; JSON printed the snapshot and
// exited successfully, so a script checking only the exit code saw a
// healthy service.
func TestStatusOfflineFailsInPlainAndJSON(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		cfg  *config.Config
	}{
		{name: "plain", cfg: &config.Config{URL: url, Plain: true}},
		{name: "json", cfg: &config.Config{URL: url, JSON: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := statusCmd(tc.cfg)
			cmd.SetContext(context.Background())
			cmd.SilenceErrors = true
			cmd.SilenceUsage = true

			original := os.Stdout
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			os.Stdout = writer
			runErr := cmd.Execute()
			os.Stdout = original
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			output, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			if runErr == nil {
				t.Fatalf("status against an offline service succeeded, output:\n%s", output)
			}
			if tc.cfg.JSON {
				var snapshot render.Snapshot
				if err := json.Unmarshal(output, &snapshot); err != nil {
					t.Fatalf("stdout is not the JSON snapshot: %v\n%s", err, output)
				}
				if snapshot.Healthy || snapshot.Error == "" {
					t.Fatalf("snapshot = %+v, want unhealthy with an error", snapshot)
				}
				if !strings.Contains(runErr.Error(), snapshot.Error) {
					t.Fatalf("returned error %q does not carry snapshot error %q", runErr, snapshot.Error)
				}
			}
		})
	}
}
