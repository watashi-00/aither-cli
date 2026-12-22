// Package scaffold generates the initial files of an Aither extension:
// manifest, initializer, LuaRocks rockspec, and smoke test. It only
// writes new local files and refuses to overwrite any existing one.
package scaffold

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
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
// directory, matching the former Lua scaffold in the runtime repo.
func NameFromPath(directory string) string {
	trimmed := strings.TrimRight(directory, `/\`)
	base := trimmed
	if index := strings.LastIndexAny(trimmed, `/\`); index >= 0 {
		base = trimmed[index+1:]
	}
	if base == "" || base == "." || base == ".." {
		return "aither-extension"
	}
	return base
}

// Write creates the scaffold files in directory, which must already
// exist. It returns the extension slug. No existing file is overwritten:
// every target is checked before the first write.
func Write(directory, name string) (string, error) {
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
	moduleSlug := strings.ReplaceAll(slug, "-", "_")
	packageName := "aither-" + slug
	moduleName := "aither.extensions." + moduleSlug

	files := []struct{ name, content string }{
		{"manifest.lua", fmt.Sprintf(`return {
    name = %s,
    version = "1.0.0",
    aither_api = ">=1, <2",
    entrypoint = "init",
    requires = {},
    provides = {}
}
`, strconv.Quote("com.example."+slug))},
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
		{packageName + "-1.0.0-1.rockspec", fmt.Sprintf(`package = %s
version = "1.0.0-1"
source = {
    url = "git+https://github.com/OWNER/REPOSITORY.git",
    tag = "v1.0.0"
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
        [ %s ] = "manifest.lua"
    }
}
`, strconv.Quote(packageName), strconv.Quote("Aither extension "+slug),
			strconv.Quote(moduleName), strconv.Quote(moduleName+".manifest"))},
		{"test_extension.lua", `local definition = dofile("init.lua")
local instance = definition.initialize({}, {})
local result = instance.run({ message = "scaffold works" })
assert(result.message == "scaffold works")
`},
	}

	for _, file := range files {
		if _, err := os.Stat(filepath.Join(directory, file.name)); err == nil {
			return "", fmt.Errorf("refusing to overwrite existing file: %s", file.name)
		}
	}
	for _, file := range files {
		path := filepath.Join(directory, file.name)
		handle, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return "", fmt.Errorf("could not create %s: %w", file.name, err)
		}
		if _, err := handle.WriteString(file.content); err != nil {
			handle.Close()
			return "", fmt.Errorf("could not write %s: %w", file.name, err)
		}
		if err := handle.Close(); err != nil {
			return "", fmt.Errorf("could not close %s: %w", file.name, err)
		}
	}
	return slug, nil
}
