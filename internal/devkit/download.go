package devkit

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxDevkitBytes = 512 << 20

// DownloadResult is one installed devkit artifact.
type DownloadResult struct {
	Entry          Entry     `json:"entry"`
	Path           string    `json:"path"`
	MetadataPath   string    `json:"metadata_path"`
	ChecksumSHA256 string    `json:"checksum_sha256"`
	DownloadedAt   time.Time `json:"downloaded_at"`
}

// Download fetches one devkit, verifies its checksum and embedded
// metadata against the selected pull request version, and only then
// installs it under dir/pr-<number>/<version>/<id>/.
func (c *Client) Download(ctx context.Context, entry Entry, dir string, force bool) (DownloadResult, error) {
	if c.token(ctx) == "" {
		return DownloadResult{}, fmt.Errorf(
			"GitHub Packages download needs authentication: configure gh with read:packages or set GH_TOKEN")
	}
	if dir == "" {
		dir = filepath.Join(".aither", "devkits")
	}
	filename := artifactFilename(entry)
	targetDir := filepath.Join(dir, fmt.Sprintf("pr-%d", entry.PRNumber), entry.Version, entry.ID)
	target := filepath.Join(targetDir, filename)
	if filename != "" && !force {
		if _, err := os.Stat(target); err == nil {
			return DownloadResult{}, fmt.Errorf("%s already exists; pass --force to replace it", target)
		}
	}
	var (
		content  []byte
		checksum string
		err      error
	)
	switch entry.PackageType {
	case "npm":
		content, checksum, err = c.downloadNPM(ctx, entry)
	case "maven":
		content, checksum, err = c.downloadMaven(ctx, entry)
	default:
		return DownloadResult{}, fmt.Errorf("unsupported devkit package type %q", entry.PackageType)
	}
	if err != nil {
		return DownloadResult{}, err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return DownloadResult{}, err
	}
	if err := writeFileAtomic(target, content, force); err != nil {
		return DownloadResult{}, err
	}
	result := DownloadResult{
		Entry: entry, Path: target,
		MetadataPath:   filepath.Join(targetDir, "metadata.json"),
		ChecksumSHA256: checksum,
		DownloadedAt:   time.Now().UTC(),
	}
	metadata, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return DownloadResult{}, err
	}
	if err := writeFileAtomic(result.MetadataPath, append(metadata, '\n'), true); err != nil {
		return DownloadResult{}, err
	}
	return result, nil
}

// DownloadMany downloads entries in order and stops at the first
// failure, leaving already installed devkits in place.
func (c *Client) DownloadMany(ctx context.Context, entries []Entry, dir string, force bool) ([]DownloadResult, error) {
	results := make([]DownloadResult, 0, len(entries))
	for _, entry := range entries {
		result, err := c.Download(ctx, entry, dir, force)
		if err != nil {
			return results, fmt.Errorf("download %s: %w", entry.ID, err)
		}
		results = append(results, result)
	}
	return results, nil
}

func (c *Client) downloadBytes(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := c.request(ctx, rawURL, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, readAPIError(resp)
	}
	defer resp.Body.Close()
	content, err := io.ReadAll(io.LimitReader(resp.Body, maxDevkitBytes+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxDevkitBytes {
		return nil, fmt.Errorf("devkit artifact exceeds %d bytes", maxDevkitBytes)
	}
	return content, nil
}

func artifactFilename(entry Entry) string {
	switch entry.PackageType {
	case "npm":
		return fmt.Sprintf("%s-%s.tgz", entry.ID, entry.Version)
	case "maven":
		return fmt.Sprintf("%s-%s.jar", entry.catalog.ArtifactID, entry.Version)
	default:
		return ""
	}
}

func (c *Client) downloadNPM(ctx context.Context, entry Entry) ([]byte, string, error) {
	downloadURL := entry.downloadURL
	integrity := entry.Integrity
	if downloadURL == "" || integrity == "" {
		versions, err := c.npmVersions(ctx, entry.catalog.PackageName)
		if err != nil {
			return nil, "", err
		}
		version, ok := versions[entry.Version]
		if !ok {
			return nil, "", fmt.Errorf("npm registry has no %s@%s", entry.catalog.PackageName, entry.Version)
		}
		downloadURL = version.Dist.Tarball
		integrity = version.Dist.Integrity
	}
	if downloadURL == "" {
		return nil, "", fmt.Errorf("npm metadata for %s@%s has no tarball", entry.catalog.PackageName, entry.Version)
	}
	if integrity == "" {
		return nil, "", fmt.Errorf("npm metadata for %s@%s has no integrity checksum", entry.catalog.PackageName, entry.Version)
	}
	content, err := c.downloadBytes(ctx, downloadURL)
	if err != nil {
		return nil, "", err
	}
	if err := verifyIntegrity(content, integrity); err != nil {
		return nil, "", err
	}
	metadata, packageName, packageVersion, err := npmMetadata(content)
	if err != nil {
		return nil, "", err
	}
	if packageName != entry.catalog.PackageName || packageVersion != entry.Version {
		return nil, "", fmt.Errorf(
			"npm tarball is %s@%s, not selected %s@%s",
			packageName, packageVersion, entry.catalog.PackageName, entry.Version)
	}
	if err := validateMetadata(metadata, entry); err != nil {
		return nil, "", err
	}
	return content, sha256Hex(content), nil
}

func (c *Client) downloadMaven(ctx context.Context, entry Entry) ([]byte, string, error) {
	groupPath := strings.ReplaceAll(entry.catalog.GroupID, ".", "/")
	base := fmt.Sprintf("%s/%s/%s/%s/%s/%s/%s-%s.jar",
		strings.TrimRight(c.MavenRegistry, "/"),
		url.PathEscape(c.Owner), url.PathEscape(c.Repository),
		groupPath, entry.catalog.ArtifactID, entry.Version,
		entry.catalog.ArtifactID, entry.Version)
	sidecar, err := c.downloadBytes(ctx, base+".sha256")
	if err != nil {
		return nil, "", fmt.Errorf("read SHA-256 sidecar: %w", err)
	}
	expected := strings.Fields(string(sidecar))
	if len(expected) == 0 || len(expected[0]) != 64 {
		return nil, "", fmt.Errorf("SHA-256 sidecar for %s is malformed", entry.Version)
	}
	if len(expected) > 1 {
		listed := strings.TrimPrefix(expected[1], "*")
		if listed != artifactFilename(entry) {
			return nil, "", fmt.Errorf(
				"SHA-256 sidecar names %s, not %s", listed, artifactFilename(entry))
		}
	}
	content, err := c.downloadBytes(ctx, base)
	if err != nil {
		return nil, "", err
	}
	checksum := sha256Hex(content)
	if !strings.EqualFold(checksum, expected[0]) {
		return nil, "", fmt.Errorf(
			"SHA-256 mismatch for %s: sidecar %s, downloaded %s",
			entry.Version, strings.ToLower(expected[0]), checksum)
	}
	metadata, err := jarMetadata(content)
	if err != nil {
		return nil, "", err
	}
	if err := validateMetadata(metadata, entry); err != nil {
		return nil, "", err
	}
	return content, checksum, nil
}

func verifyIntegrity(content []byte, integrity string) error {
	algorithm, encoded, ok := strings.Cut(integrity, "-")
	if !ok {
		return fmt.Errorf("malformed npm integrity %q", integrity)
	}
	expected, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return fmt.Errorf("malformed npm integrity %q", integrity)
	}
	var actual []byte
	switch algorithm {
	case "sha512":
		sum := sha512.Sum512(content)
		actual = sum[:]
	case "sha256":
		sum := sha256.Sum256(content)
		actual = sum[:]
	default:
		return fmt.Errorf("unsupported npm integrity algorithm %q", algorithm)
	}
	if !bytes.Equal(actual, expected) {
		return fmt.Errorf("npm integrity mismatch: registry %s, downloaded %s-%s",
			integrity, algorithm, base64.StdEncoding.EncodeToString(actual))
	}
	return nil
}

func npmMetadata(content []byte) (Metadata, string, string, error) {
	gzipReader, err := gzip.NewReader(bytes.NewReader(content))
	if err != nil {
		return Metadata{}, "", "", fmt.Errorf("read npm tarball: %w", err)
	}
	defer gzipReader.Close()
	tarReader := tar.NewReader(gzipReader)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Metadata{}, "", "", fmt.Errorf("read npm tarball: %w", err)
		}
		if header.Name != "package/package.json" {
			continue
		}
		var payload struct {
			Name     string   `json:"name"`
			Version  string   `json:"version"`
			Metadata Metadata `json:"aitherDevkit"`
		}
		if err := json.NewDecoder(io.LimitReader(tarReader, 1<<20)).Decode(&payload); err != nil {
			return Metadata{}, "", "", fmt.Errorf("read package.json in npm tarball: %w", err)
		}
		if payload.Metadata.ID == "" {
			return Metadata{}, "", "", fmt.Errorf("npm tarball has no aitherDevkit metadata")
		}
		return payload.Metadata, payload.Name, payload.Version, nil
	}
	return Metadata{}, "", "", fmt.Errorf("npm tarball has no package/package.json")
}

func jarMetadata(content []byte) (Metadata, error) {
	reader, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return Metadata{}, fmt.Errorf("read Java devkit jar: %w", err)
	}
	for _, file := range reader.File {
		if file.Name != "aither-devkit.json" {
			continue
		}
		handle, err := file.Open()
		if err != nil {
			return Metadata{}, err
		}
		defer handle.Close()
		var metadata Metadata
		if err := json.NewDecoder(io.LimitReader(handle, 1<<20)).Decode(&metadata); err != nil {
			return Metadata{}, fmt.Errorf("read aither-devkit.json in jar: %w", err)
		}
		return metadata, nil
	}
	return Metadata{}, fmt.Errorf("Java devkit jar has no aither-devkit.json")
}

func validateMetadata(metadata Metadata, entry Entry) error {
	if metadata.ID != entry.ID || metadata.Kind != entry.Kind ||
		metadata.Platform != entry.Platform || metadata.BaseVersion != entry.BaseVersion ||
		metadata.PRNumber != entry.PRNumber ||
		!strings.HasPrefix(strings.ToLower(metadata.Commit), entry.Commit) {
		return fmt.Errorf(
			"embedded devkit metadata does not match selected version %s: %+v",
			entry.Version, metadata)
	}
	if metadata.Author == "" {
		return fmt.Errorf("embedded devkit metadata has no author")
	}
	if entry.Author != "" && metadata.Author != entry.Author {
		return fmt.Errorf(
			"embedded devkit author %s does not match pull request author %s",
			metadata.Author, entry.Author)
	}
	return nil
}

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func writeFileAtomic(path string, content []byte, force bool) error {
	directory := filepath.Dir(path)
	temp, err := os.CreateTemp(directory, ".aither-download-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if _, err := temp.Write(content); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if force {
		return os.Rename(tempName, path)
	}
	if err := os.Link(tempName, path); err != nil {
		return err
	}
	return os.Remove(tempName)
}
