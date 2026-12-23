package extension

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Dependency resolution for official installs. The resolver plans
// the whole graph before installing anything: every candidate is
// downloaded into staging and checked against all restrictions
// declared on it and against the runtime compatibility, and only a
// complete plan is moved into place, dependencies first. A missing,
// incompatible, or cyclic dependency therefore installs nothing and
// leaves previous installations untouched.
//
// A requirement names an extension by its manifest name, such as
// "dev.aither.metrics >= 0.1.0"; it resolves to the official
// extension with the same final name segment, "metrics". An
// extension already installed under the target directory at a
// satisfying, supported version is kept and not reinstalled, but
// its own requirements are still resolved.

type dependencyConstraint struct {
	dependent   string // manifest name of the extension declaring it
	requirement Requirement
}

type installedExtension struct {
	path   string
	status Status
	err    error // manifest present but unreadable or invalid
}

type planNode struct {
	short     string
	manifest  Manifest
	staged    *stagedExtension
	installed *installedExtension
}

func (node *planNode) result() InstallResult {
	if node.installed != nil {
		return InstallResult{
			Name: node.short, Version: node.manifest.Version,
			Source: "installed", Path: node.installed.path,
			AlreadyInstalled: true, Status: node.installed.status,
		}
	}
	return node.staged.result()
}

type dependencyResolver struct {
	client *OfficialClient
	dir    string
	force  bool

	releasesByName map[string][]officialRelease
	installed      map[string]*installedExtension
	constraints    map[string][]dependencyConstraint
	stagedCache    map[string]*stagedExtension
	allStaged      []*stagedExtension

	dev        *devCatalog
	devCommit  string
	devArchive []byte
}

func newDependencyResolver(
	ctx context.Context, client *OfficialClient, dir string, force bool,
) (*dependencyResolver, error) {
	releases, err := client.releases(ctx)
	if err != nil {
		return nil, err
	}
	resolver := &dependencyResolver{
		client: client, dir: dir, force: force,
		releasesByName: map[string][]officialRelease{},
		installed:      scanInstalledExtensions(dir),
		constraints:    map[string][]dependencyConstraint{},
		stagedCache:    map[string]*stagedExtension{},
	}
	for _, release := range releases {
		resolver.releasesByName[release.name] = append(
			resolver.releasesByName[release.name], release)
	}
	for name := range resolver.releasesByName {
		versions := resolver.releasesByName[name]
		sort.Slice(versions, func(i, j int) bool {
			if comparison := compareVersions(versions[i].version, versions[j].version); comparison != 0 {
				return comparison > 0
			}
			return versions[i].tag > versions[j].tag
		})
		resolver.releasesByName[name] = versions
	}
	return resolver, nil
}

// scanInstalledExtensions indexes dir/*/manifest.lua by directory
// name and by the final segment of the manifest name, so a
// requirement finds the installed copy either way. An unreadable
// manifest is recorded, not fatal: it only matters when something
// actually requires that extension.
func scanInstalledExtensions(dir string) map[string]*installedExtension {
	installed := map[string]*installedExtension{}
	matches, _ := filepath.Glob(filepath.Join(dir, "*", "manifest.lua"))
	for _, match := range matches {
		path := filepath.Dir(match)
		entry := &installedExtension{path: path}
		status, err := CheckPath(path, CurrentCompatibility)
		if err != nil {
			entry.err = err
		} else {
			entry.status = status
		}
		if _, exists := installed[filepath.Base(path)]; !exists {
			installed[filepath.Base(path)] = entry
		}
		if err == nil {
			leaf := Requirement{Name: status.Manifest.Name}.ShortName()
			if _, exists := installed[leaf]; !exists {
				installed[leaf] = entry
			}
		}
	}
	return installed
}

func (resolver *dependencyResolver) cleanup() {
	for _, staged := range resolver.allStaged {
		_ = os.RemoveAll(staged.staging)
	}
}

// install plans the graph rooted at name and commits it. Planning
// restarts when a restriction discovered late invalidates a version
// chosen earlier; restrictions only accumulate, so each restart is
// triggered by a new one and planning terminates.
func (resolver *dependencyResolver) install(ctx context.Context, name string) (InstallResult, error) {
	for attempt := 0; attempt < 64; attempt++ {
		planned := map[string]*planNode{}
		var order []*planNode
		restart, err := resolver.visit(ctx, name, nil, nil, planned, &order)
		if err != nil {
			return InstallResult{}, err
		}
		if restart {
			continue
		}
		if err := resolver.commit(order); err != nil {
			return InstallResult{}, err
		}
		result := planned[name].result()
		for _, node := range order {
			if node.short != name {
				result.Dependencies = append(result.Dependencies, node.result())
			}
		}
		return result, nil
	}
	return InstallResult{}, fmt.Errorf(
		"dependency resolution for %s did not converge", name)
}

// visit adds short and its transitive requirements to the plan,
// dependencies before dependents in order. It reports restart when
// a restriction just discovered conflicts with a version already
// planned, so planning can choose again with every restriction
// known so far.
func (resolver *dependencyResolver) visit(
	ctx context.Context, short string, via *dependencyConstraint,
	stack []string, planned map[string]*planNode, order *[]*planNode,
) (bool, error) {
	for _, inStack := range stack {
		if inStack == short {
			cycle := append(append([]string{}, stack...), short)
			return false, fmt.Errorf(
				"extension dependency cycle detected: %s",
				strings.Join(cycle, " -> "))
		}
	}
	if node, exists := planned[short]; exists {
		if via != nil && !via.requirement.SatisfiedBy(node.manifest.Version) {
			return true, nil
		}
		return false, nil
	}

	node, err := resolver.candidate(ctx, short, via == nil)
	if err != nil {
		return false, err
	}
	if via != nil && !resolver.satisfiesAll(short, node.manifest.Version) {
		return false, resolver.incompatibleError(short,
			fmt.Sprintf("official %s is version %s", short, node.manifest.Version))
	}
	planned[short] = node
	stack = append(stack, short)
	for _, requirement := range node.manifest.Requires {
		dependency := requirement.ShortName()
		if err := validateOfficialName(dependency); err != nil {
			return false, fmt.Errorf(
				"extension %s requires %q, which does not name an official extension",
				node.manifest.Name, requirement.String())
		}
		constraint := dependencyConstraint{
			dependent: node.manifest.Name, requirement: requirement,
		}
		resolver.addConstraint(dependency, constraint)
		restart, err := resolver.visit(ctx, dependency, &constraint, stack, planned, order)
		if err != nil || restart {
			return restart, err
		}
	}
	*order = append(*order, node)
	return false, nil
}

func (resolver *dependencyResolver) addConstraint(short string, constraint dependencyConstraint) {
	for _, existing := range resolver.constraints[short] {
		if existing == constraint {
			return
		}
	}
	resolver.constraints[short] = append(resolver.constraints[short], constraint)
}

func (resolver *dependencyResolver) satisfiesAll(short, version string) bool {
	for _, constraint := range resolver.constraints[short] {
		if !constraint.requirement.SatisfiedBy(version) {
			return false
		}
	}
	return true
}

func (resolver *dependencyResolver) prereleaseRequested(short string) bool {
	for _, constraint := range resolver.constraints[short] {
		if isPrerelease(constraint.requirement.Version) {
			return true
		}
	}
	return false
}

func (resolver *dependencyResolver) describeConstraints(short string) string {
	parts := make([]string, len(resolver.constraints[short]))
	for i, constraint := range resolver.constraints[short] {
		parts[i] = fmt.Sprintf("extension %s requires %q",
			constraint.dependent, constraint.requirement.String())
	}
	return strings.Join(parts, "; ")
}

func (resolver *dependencyResolver) incompatibleError(short, detail string) error {
	return fmt.Errorf("%s, but %s does not satisfy the restriction",
		resolver.describeConstraints(short), detail)
}

func (resolver *dependencyResolver) compatibilityError(short string, manifest Manifest) error {
	if len(resolver.constraints[short]) == 0 {
		return fmt.Errorf(
			"official extension %s declares compatibility %d, which runtime compatibility %d does not support",
			short, manifest.Compatibility, CurrentCompatibility)
	}
	return fmt.Errorf(
		"%s, but %s %s declares compatibility %d, which runtime compatibility %d does not support",
		resolver.describeConstraints(short), short, manifest.Version,
		manifest.Compatibility, CurrentCompatibility)
}

// candidate picks the node for short: the installed copy when it
// already satisfies every restriction, otherwise the highest
// official release satisfying them, otherwise the development
// snapshot on main. The root always installs fresh.
func (resolver *dependencyResolver) candidate(
	ctx context.Context, short string, root bool,
) (*planNode, error) {
	if !root {
		if node, done, err := resolver.installedCandidate(short); done || err != nil {
			return node, err
		}
	}

	releases := resolver.releasesByName[short]
	if len(releases) > 0 {
		var satisfying []officialRelease
		for _, release := range releases {
			if root || resolver.satisfiesAll(short, release.version) {
				satisfying = append(satisfying, release)
			}
		}
		if len(satisfying) == 0 {
			versions := make([]string, len(releases))
			for i, release := range releases {
				versions[i] = release.version
			}
			return nil, resolver.incompatibleError(short, fmt.Sprintf(
				"official %s version(s) %s", short, strings.Join(versions, ", ")))
		}
		// Stable releases first. A prerelease only wins when no
		// stable release satisfies the restrictions and the
		// runtime compatibility, or a restriction explicitly
		// names a prerelease.
		ordered := append([]officialRelease(nil), satisfying...)
		sort.SliceStable(ordered, func(i, j int) bool {
			return preferredRelease(ordered[i], ordered[j])
		})
		if !resolver.prereleaseRequested(short) {
			var stable, prereleases []officialRelease
			for _, release := range ordered {
				if isPrerelease(release.version) {
					prereleases = append(prereleases, release)
				} else {
					stable = append(stable, release)
				}
			}
			ordered = append(stable, prereleases...)
		}
		var compatibilityErr error
		for _, release := range ordered {
			node, err := resolver.stageReleaseNode(ctx, short, release, root)
			if err == nil {
				return node, nil
			}
			var unsupported *unsupportedCompatibilityError
			if !errors.As(err, &unsupported) {
				return nil, err
			}
			compatibilityErr = err
		}
		return nil, compatibilityErr
	}

	catalog, err := resolver.devCatalog(ctx)
	if err != nil {
		return nil, err
	}
	_, found := catalog.entry(short)
	if !found {
		if root {
			return nil, resolver.rootNotFoundError(short, catalog)
		}
		return nil, fmt.Errorf(
			"%s, but %s was not found in the official repository",
			resolver.describeConstraints(short), short)
	}
	if manifest, known := catalog.manifests[short]; known && !root &&
		!resolver.satisfiesAll(short, manifest.Version) {
		return nil, resolver.incompatibleError(short, fmt.Sprintf(
			"official %s on %s is version %s", short, OfficialBranch, manifest.Version))
	}
	return resolver.stageDevNode(ctx, short, root)
}

// installedCandidate returns the installed node when a satisfying,
// supported copy is already present. done is false when resolution
// should continue to the official repository, replacing the
// installed copy. A present but invalid or foreign directory is an
// explicit error unless force replaces it.
func (resolver *dependencyResolver) installedCandidate(short string) (*planNode, bool, error) {
	installed, exists := resolver.installed[short]
	if !exists {
		return nil, false, nil
	}
	if installed.err != nil {
		if !resolver.force {
			return nil, false, fmt.Errorf(
				"%s, but %s is already present at %s and its manifest is invalid: %v; pass --force to replace it",
				resolver.describeConstraints(short), short, installed.path, installed.err)
		}
		return nil, false, nil
	}
	manifest := installed.status.Manifest
	leaf := Requirement{Name: manifest.Name}.ShortName()
	if leaf != short {
		if !resolver.force {
			return nil, false, fmt.Errorf(
				"%s, but %s already holds extension %s; pass --force to replace it",
				resolver.describeConstraints(short), installed.path, manifest.Name)
		}
		return nil, false, nil
	}
	if installed.status.Supported && resolver.satisfiesAll(short, manifest.Version) {
		return &planNode{
			short: short, manifest: manifest, installed: installed,
		}, true, nil
	}
	return nil, false, nil
}

func (resolver *dependencyResolver) rootNotFoundError(short string, catalog *devCatalog) error {
	available := map[string]bool{}
	for name := range resolver.releasesByName {
		available[name] = true
	}
	for _, entry := range catalog.entries {
		available[entry.Name] = true
	}
	names := make([]string, 0, len(available))
	for name := range available {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return fmt.Errorf(
			"official extension %q not found: no release and no %s/manifest.lua on %s",
			short, short, OfficialBranch)
	}
	return fmt.Errorf(
		"official extension %q not found: no release and no %s/manifest.lua on %s; available: %s",
		short, short, OfficialBranch, strings.Join(names, ", "))
}

func (resolver *dependencyResolver) stageReleaseNode(
	ctx context.Context, short string, release officialRelease, root bool,
) (*planNode, error) {
	key := short + "@release@" + release.version
	staged, cached := resolver.stagedCache[key]
	if !cached {
		var err error
		staged, err = resolver.client.stageRelease(ctx, short, release, resolver.dir)
		if staged != nil {
			resolver.allStaged = append(resolver.allStaged, staged)
		}
		if err != nil {
			return nil, err
		}
		resolver.stagedCache[key] = staged
	}
	return resolver.stagedNode(short, staged, root)
}

func (resolver *dependencyResolver) stageDevNode(
	ctx context.Context, short string, root bool,
) (*planNode, error) {
	key := short + "@dev"
	staged, cached := resolver.stagedCache[key]
	if !cached {
		commit, archive, err := resolver.devSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		staged, err = resolver.client.stageDevSnapshot(short, resolver.dir, commit, archive)
		if staged != nil {
			resolver.allStaged = append(resolver.allStaged, staged)
		}
		if err != nil {
			return nil, err
		}
		resolver.stagedCache[key] = staged
	}
	return resolver.stagedNode(short, staged, root)
}

type unsupportedCompatibilityError struct {
	err error
}

func (e *unsupportedCompatibilityError) Error() string { return e.err.Error() }
func (e *unsupportedCompatibilityError) Unwrap() error { return e.err }

func (resolver *dependencyResolver) stagedNode(
	short string, staged *stagedExtension, root bool,
) (*planNode, error) {
	manifest := staged.status.Manifest
	if !staged.status.Supported {
		return nil, &unsupportedCompatibilityError{
			err: resolver.compatibilityError(short, manifest),
		}
	}
	// Replacing an installed copy keeps its directory, even when it
	// differs from the official short name.
	staged.target = filepath.Join(resolver.dir, short)
	if installed, exists := resolver.installed[short]; exists && !root {
		staged.target = installed.path
	}
	return &planNode{short: short, manifest: manifest, staged: staged}, nil
}

func (resolver *dependencyResolver) devCatalog(ctx context.Context) (*devCatalog, error) {
	if resolver.dev == nil {
		catalog, err := resolver.client.devCatalog(ctx)
		if err != nil {
			return nil, err
		}
		resolver.dev = catalog
	}
	return resolver.dev, nil
}

func (resolver *dependencyResolver) devSnapshot(ctx context.Context) (string, []byte, error) {
	if resolver.devArchive != nil {
		return resolver.devCommit, resolver.devArchive, nil
	}
	commit, err := resolver.client.headCommit(ctx)
	if err != nil {
		return "", nil, err
	}
	archiveURL := fmt.Sprintf("%s/%s/%s/tar.gz/%s",
		resolver.client.CodeloadBaseURL, OfficialOwner, OfficialRepo, commit)
	archive, err := resolver.client.fetch(ctx, archiveURL, maxOfficialArchiveBytes, false)
	if err != nil {
		return "", nil, fmt.Errorf(
			"download %s archive at %s: %w", OfficialRepo, commit, err)
	}
	resolver.devCommit = commit
	resolver.devArchive = archive
	return commit, archive, nil
}

// commit moves every staged node into place in plan order, backing
// up whatever it replaces. A failure rolls the whole plan back, so
// the target directory never holds half an installation.
func (resolver *dependencyResolver) commit(order []*planNode) error {
	type committedNode struct {
		node   *planNode
		backup string
	}
	var committed []committedNode
	rollback := func() {
		for i := len(committed) - 1; i >= 0; i-- {
			_ = os.RemoveAll(committed[i].node.staged.target)
			if committed[i].backup != "" {
				_ = os.Rename(committed[i].backup, committed[i].node.staged.target)
			}
		}
	}
	for _, node := range order {
		if node.staged == nil {
			continue
		}
		staged := node.staged
		backup := ""
		if _, err := os.Stat(staged.target); err == nil {
			path, err := backupPath(resolver.dir, node.short)
			if err != nil {
				rollback()
				return err
			}
			if err := os.Rename(staged.target, path); err != nil {
				rollback()
				return err
			}
			backup = path
		} else if err != nil && !os.IsNotExist(err) {
			rollback()
			return err
		}
		committed = append(committed, committedNode{node: node, backup: backup})
		if err := os.Rename(staged.staging, staged.target); err != nil {
			rollback()
			return err
		}
		if absolute, err := filepath.Abs(filepath.Join(staged.target, "manifest.lua")); err == nil {
			staged.status.Manifest.Path = absolute
		} else {
			staged.status.Manifest.Path = filepath.Join(staged.target, "manifest.lua")
		}
	}
	for _, entry := range committed {
		if entry.backup != "" {
			_ = os.RemoveAll(entry.backup)
		}
	}
	return nil
}

func backupPath(dir, short string) (string, error) {
	handle, err := os.CreateTemp(dir, ".aither-backup-"+short+"-*")
	if err != nil {
		return "", err
	}
	path := handle.Name()
	if err := handle.Close(); err != nil {
		return "", err
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return path, nil
}
