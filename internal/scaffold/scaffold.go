// Package scaffold generates the initial files of an Aither extension:
// manifest, initializer, typed function declaration, LuaRocks
// rockspec, and smoke test. It only writes new local files and
// refuses to overwrite any existing one.
package scaffold

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/watashi-00/aither-cli/internal/extension"
)

var (
	nonWordRun  = regexp.MustCompile(`[^a-z0-9]+`)
	startsAlpha = regexp.MustCompile(`^[a-z]`)
)

// NormalizeName turns an extension name into the slug used in the
// generated manifest, package, and module names.
func NormalizeName(name string) (string, error) {
	slug := nonWordRun.ReplaceAllString(strings.ToLower(name), "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return "", fmt.Errorf("extension name must contain at least one letter or number")
	}
	if !startsAlpha.MatchString(slug) {
		slug = "extension-" + slug
	}
	return slug, nil
}

// NameFromPath derives the default extension name from the target
// directory, resolving "." and ".." to the directory they name.
func NameFromPath(directory string) string {
	if directory == "" {
		directory = "."
	}
	if absolute, err := filepath.Abs(directory); err == nil {
		directory = absolute
	}
	base := filepath.Base(directory)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "aither-extension"
	}
	return base
}

// Options carries the three manifest versions written by the scaffold.
type Options struct {
	Version       string
	AitherVersion string
	Compatibility int
}

// DefaultOptions returns the current extension, Aither, and
// compatibility versions for a new scaffold.
func DefaultOptions() Options {
	return Options{
		Version:       "1.0.0",
		AitherVersion: extension.CurrentAitherVersion,
		Compatibility: extension.CurrentCompatibility,
	}
}

// Write creates the scaffold files in directory, creating the
// directory when needed. It returns the extension slug. No existing
// file is overwritten: every target is checked before the first
// write, and a failed write removes the files this call created.
func Write(directory, name string) (string, error) {
	return WriteWithOptions(directory, name, DefaultOptions())
}

// WriteWithOptions is Write with explicit manifest versions.
func WriteWithOptions(directory, name string, options Options) (string, error) {
	if strings.ContainsAny(directory, ";\r\n") {
		return "", fmt.Errorf("extension path must not contain semicolons or line breaks")
	}
	if directory == "" {
		directory = "."
	}
	slug, err := NormalizeName(name)
	if err != nil {
		return "", err
	}
	manifest := extension.Manifest{
		Name:          "com.example." + slug,
		Version:       options.Version,
		AitherVersion: options.AitherVersion,
		Compatibility: options.Compatibility,
		Entrypoint:    "init",
		Functions:     "functions",
	}
	if err := manifest.Validate(); err != nil {
		return "", err
	}
	moduleSlug := strings.ReplaceAll(slug, "-", "_")
	packageName := "aither-" + slug
	moduleName := "aither.extensions." + moduleSlug

	files := []struct{ name, content string }{
		{"manifest.lua", fmt.Sprintf(`return {
    name = %s,
    version = %s,
    aither_version = %s,
    compatibility = %d,
    entrypoint = "init",
    functions = "functions",
    requires = {},
    provides = {}
}
`, strconv.Quote(manifest.Name), strconv.Quote(manifest.Version),
			strconv.Quote(manifest.AitherVersion), manifest.Compatibility)},
		{"init.lua", fmt.Sprintf(`return {
    initialize = function(runtime, config)
        return {
            run = function(arguments)
                return {
                    message = arguments.message or "Hello from %s"
                }
            end
        }
    end
}
`, slug)},
		{"functions.lua", `-- Typed declaration of the operations this extension exposes. The
-- Runtime validates declared calls at the boundary and SDKs build typed
-- interfaces from this file automatically. Types: string, integer,
-- float, number (accepts integer and float), boolean, table with named
-- fields, array, and map, each optionally optional; numeric types may
-- declare min and max. Full type table and SDK conversions:
-- https://github.com/watashi-00/Aither/blob/main/docs/extensions.md
return {
    run = {
        description = "Run the extension with an optional message.",
        params = {
            message = { type = "string", optional = true }
        },
        returns = {
            type = "table",
            fields = {
                message = "string"
            }
        }
    }
}
`},
		{packageName + "-" + options.Version + "-1.rockspec", fmt.Sprintf(`package = %s
version = %s
source = {
    url = "git+https://github.com/OWNER/REPOSITORY.git",
    tag = %s
}
description = {
    summary = %s,
    detailed = "Generated Aither extension scaffold.",
    license = "MIT"
}
dependencies = {
    "lua >= 5.5"
}
build = {
    type = "builtin",
    modules = {
        [ %s ] = "init.lua",
        [ %s ] = "manifest.lua",
        [ %s ] = "functions.lua"
    }
}
`, strconv.Quote(packageName), strconv.Quote(options.Version+"-1"),
			strconv.Quote("v"+options.Version), strconv.Quote("Aither extension "+slug),
			strconv.Quote(moduleName), strconv.Quote(moduleName+".manifest"),
			strconv.Quote(moduleName+".functions"))},
		{"test_extension.lua", `local definition = dofile("init.lua")
local instance = definition.initialize({}, {})
local result = instance.run({ message = "scaffold works" })
assert(result.message == "scaffold works")
`},
	}

	if info, err := os.Stat(directory); err == nil && !info.IsDir() {
		return "", fmt.Errorf("extension path %s is not a directory", directory)
	} else if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", fmt.Errorf("could not create extension directory %s: %w", directory, err)
	}
	for _, file := range files {
		if _, err := os.Stat(filepath.Join(directory, file.name)); err == nil {
			return "", fmt.Errorf("refusing to overwrite existing file: %s", file.name)
		}
	}
	var created []string
	cleanup := func() {
		for _, path := range created {
			_ = os.Remove(path)
		}
	}
	for _, file := range files {
		path := filepath.Join(directory, file.name)
		handle, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			cleanup()
			return "", fmt.Errorf("could not create %s: %w", file.name, err)
		}
		created = append(created, path)
		if _, err := handle.WriteString(file.content); err != nil {
			handle.Close()
			cleanup()
			return "", fmt.Errorf("could not write %s: %w", file.name, err)
		}
		if err := handle.Close(); err != nil {
			cleanup()
			return "", fmt.Errorf("could not close %s: %w", file.name, err)
		}
	}
	return slug, nil
}
