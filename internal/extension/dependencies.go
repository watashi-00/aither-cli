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
// An extension is identified by its full manifest name. A
// requirement such as "dev.aither.metrics >= 0.1.0" is satisfied
// only by an extension whose manifest declares exactly that name;
// the final name segment, "metrics", is just how the official
// repository and the install directory name it. Two namespaces
// sharing a final segment are different extensions: they never
// merge into one plan node, and when both would install into the
// same directory the plan is an explicit conflict instead of one
// silently replacing the other.
//
// Resolution is a backtracking search over version choices, root
// included. Candidates are tried in preference order (a satisfying
// installed copy first, then stable releases from highest to
// lowest, then prereleases, then the development snapshot when no
// release exists). When a choice makes a transitive requirement
// unsatisfiable, the search retracts that choice together with
// every restriction it declared and tries the next candidate, so a
// lower version whose own requirements resolve wins over a higher
// version whose requirements do not.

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
	identity  string // full manifest name
	short     string // final name segment: official and directory name
	manifest  Manifest
	staged    *stagedExtension
	installed *installedExtension
	root      bool
}

func (node *planNode) target() string {
	if node.installed != nil {
		return node.installed.path
	}
	return node.staged.target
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

	releasesByName      map[string][]officialRelease
	installedByIdentity map[string]*installedExtension
	installedByDir      map[string]*installedExtension
	stagedCache         map[string]*stagedExtension
	allStaged           []*stagedExtension
	failedStates        map[string]error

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
		stagedCache:    map[string]*stagedExtension{},
		failedStates:   map[string]error{},
	}
	resolver.installedByIdentity, resolver.installedByDir =
		scanInstalledExtensions(dir)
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

// scanInstalledExtensions indexes dir/*/manifest.lua by the full
// manifest name it declares and by directory name. The identity
// index finds a satisfying copy wherever it sits; the directory
// index detects a foreign or invalid occupant of the directory an
// official install would move into. An unreadable manifest is
// recorded, not fatal: it only matters when something actually
// requires that extension or needs its directory.
func scanInstalledExtensions(dir string) (
	byIdentity, byDir map[string]*installedExtension,
) {
	byIdentity = map[string]*installedExtension{}
	byDir = map[string]*installedExtension{}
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
		if _, exists := byDir[filepath.Base(path)]; !exists {
			byDir[filepath.Base(path)] = entry
		}
		if err == nil {
			if _, exists := byIdentity[status.Manifest.Name]; !exists {
				byIdentity[status.Manifest.Name] = entry
			}
		}
	}
	return byIdentity, byDir
}

func (resolver *dependencyResolver) cleanup() {
	for _, staged := range resolver.allStaged {
		_ = os.RemoveAll(staged.staging)
	}
}

// resolutionState is one node of the backtracking search: the
// version chosen so far for each identity, every restriction those
// choices declared, and the identities still to choose, in
// discovery order. Branching clones the state, so retracting a
// choice also retracts the restrictions it declared.
type resolutionState struct {
	assigned    map[string]*planNode
	constraints map[string][]dependencyConstraint
	pending     []string
	root        *planNode
}

func (state *resolutionState) clone() *resolutionState {
	next := &resolutionState{
		assigned:    make(map[string]*planNode, len(state.assigned)),
		constraints: make(map[string][]dependencyConstraint, len(state.constraints)),
		pending:     append([]string(nil), state.pending...),
		root:        state.root,
	}
	for identity, node := range state.assigned {
		next.assigned[identity] = node
	}
	for identity, constraints := range state.constraints {
		next.constraints[identity] = append([]dependencyConstraint(nil), constraints...)
	}
	return next
}

// signature identifies a search state for memoizing failures, so
// the same dead combination of choices and restrictions is never
// explored twice through different discovery orders.
func (state *resolutionState) signature() string {
	var parts []string
	for identity, node := range state.assigned {
		source := "installed"
		if node.staged != nil {
			source = node.staged.source
		}
		parts = append(parts, "="+identity+"@"+node.manifest.Version+"/"+source)
	}
	for identity, constraints := range state.constraints {
		for _, constraint := range constraints {
			parts = append(parts, "?"+identity+"<"+constraint.dependent+
				":"+constraint.requirement.String())
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "\n")
}

func satisfiesConstraints(constraints []dependencyConstraint, version string) bool {
	for _, constraint := range constraints {
		if !constraint.requirement.SatisfiedBy(version) {
			return false
		}
	}
	return true
}

func describeConstraints(constraints []dependencyConstraint) string {
	parts := make([]string, len(constraints))
	for i, constraint := range constraints {
		parts[i] = fmt.Sprintf("extension %s requires %q",
			constraint.dependent, constraint.requirement.String())
	}
	return strings.Join(parts, "; ")
}

func incompatibleError(constraints []dependencyConstraint, detail string) error {
	return fmt.Errorf("%s, but %s does not satisfy the restriction",
		describeConstraints(constraints), detail)
}

// install plans the graph rooted at the official short name and
// commits it. The root version is a search choice like any other:
// when the highest root release declares requirements nothing can
// satisfy, the next root candidate is tried.
func (resolver *dependencyResolver) install(ctx context.Context, name string) (InstallResult, error) {
	choices, err := resolver.choices("", name, nil, true)
	if err != nil {
		return InstallResult{}, err
	}
	var firstErr error
	for _, choice := range choices {
		candidate, skipErr, err := resolver.materialize(ctx, choice, "", name, nil, true)
		if err != nil {
			return InstallResult{}, err
		}
		if skipErr != nil {
			if firstErr == nil {
				firstErr = skipErr
			}
			continue
		}
		state := &resolutionState{
			assigned:    map[string]*planNode{},
			constraints: map[string][]dependencyConstraint{},
		}
		if err := resolver.assign(state, candidate); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		solved, err := resolver.solve(ctx, state)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		order, err := installOrder(solved)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := resolver.commit(order); err != nil {
			return InstallResult{}, err
		}
		result := solved.root.result()
		for _, node := range order {
			if !node.root {
				result.Dependencies = append(result.Dependencies, node.result())
			}
		}
		return result, nil
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("official extension %s has no usable release", name)
	}
	return InstallResult{}, firstErr
}

// solve chooses a version for every pending identity, backtracking
// over earlier choices when a later requirement cannot be met. The
// error of the most preferred branch is the one reported when the
// whole search fails.
func (resolver *dependencyResolver) solve(
	ctx context.Context, state *resolutionState,
) (*resolutionState, error) {
	identity := ""
	for _, pending := range state.pending {
		if _, done := state.assigned[pending]; !done {
			identity = pending
			break
		}
	}
	if identity == "" {
		if _, err := installOrder(state); err != nil {
			return nil, err
		}
		return state, nil
	}
	signature := state.signature()
	if err, failed := resolver.failedStates[signature]; failed {
		return nil, err
	}
	solved, err := resolver.solvePending(ctx, state, identity)
	if err != nil {
		resolver.failedStates[signature] = err
	}
	return solved, err
}

func (resolver *dependencyResolver) solvePending(
	ctx context.Context, state *resolutionState, identity string,
) (*resolutionState, error) {
	short := Requirement{Name: identity}.ShortName()
	constraints := state.constraints[identity]
	choices, err := resolver.choices(identity, short, constraints, false)
	if err != nil {
		return nil, err
	}
	var firstErr error
	for _, choice := range choices {
		candidate, skipErr, err := resolver.materialize(
			ctx, choice, identity, short, constraints, false)
		if err != nil {
			return nil, err
		}
		if skipErr != nil {
			if firstErr == nil {
				firstErr = skipErr
			}
			continue
		}
		next := state.clone()
		if err := resolver.assign(next, candidate); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		solved, err := resolver.solve(ctx, next)
		if err == nil {
			return solved, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr
}

// assign records a chosen candidate and the restrictions it
// declares. It fails the branch when a new restriction conflicts
// with a version already chosen, or when two distinct identities
// would install into the same directory.
func (resolver *dependencyResolver) assign(state *resolutionState, node *planNode) error {
	for _, other := range state.assigned {
		if other.identity != node.identity && other.target() == node.target() {
			return fmt.Errorf(
				"extension dependency conflict: %s and %s would both install to %s; "+
					"extensions with the same final name segment cannot share an install directory",
				other.identity, node.identity, node.target())
		}
	}
	state.assigned[node.identity] = node
	if node.root {
		state.root = node
	}
	for _, requirement := range node.manifest.Requires {
		if err := validateOfficialName(requirement.ShortName()); err != nil {
			return fmt.Errorf(
				"extension %s requires %q, which does not name an official extension",
				node.manifest.Name, requirement.String())
		}
		constraint := dependencyConstraint{
			dependent: node.manifest.Name, requirement: requirement,
		}
		constraints := state.constraints[requirement.Name]
		known := false
		for _, existing := range constraints {
			if existing == constraint {
				known = true
				break
			}
		}
		if !known {
			constraints = append(constraints, constraint)
			state.constraints[requirement.Name] = constraints
		}
		if chosen, done := state.assigned[requirement.Name]; done {
			if !satisfiesConstraints(constraints, chosen.manifest.Version) {
				return incompatibleError(constraints, fmt.Sprintf(
					"%s is version %s", requirement.Name, chosen.manifest.Version))
			}
			continue
		}
		queued := false
		for _, pending := range state.pending {
			if pending == requirement.Name {
				queued = true
				break
			}
		}
		if !queued {
			state.pending = append(state.pending, requirement.Name)
		}
	}
	return nil
}

// installOrder lists the plan dependencies before dependents,
// following requirement order from the root. A cycle in the chosen
// graph is an error naming the cycle by final name segment.
func installOrder(state *resolutionState) ([]*planNode, error) {
	var order []*planNode
	done := map[string]bool{}
	var stack []string
	var visit func(node *planNode) error
	visit = func(node *planNode) error {
		if done[node.identity] {
			return nil
		}
		for i, inStack := range stack {
			if inStack == node.identity {
				cycle := append(append([]string{}, stack[i:]...), node.identity)
				shorts := make([]string, len(cycle))
				for j, identity := range cycle {
					shorts[j] = Requirement{Name: identity}.ShortName()
				}
				return fmt.Errorf(
					"extension dependency cycle detected: %s",
					strings.Join(shorts, " -> "))
			}
		}
		stack = append(stack, node.identity)
		for _, requirement := range node.manifest.Requires {
			dependency, chosen := state.assigned[requirement.Name]
			if !chosen {
				return fmt.Errorf(
					"extension %s requires %q, which is not in the install plan",
					node.manifest.Name, requirement.String())
			}
			if err := visit(dependency); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		done[node.identity] = true
		order = append(order, node)
		return nil
	}
	if err := visit(state.root); err != nil {
		return nil, err
	}
	return order, nil
}

// candidateChoice is one version choice for an identity, before
// anything is downloaded: a satisfying installed copy, one official
// release, or the development snapshot. Choices materialize lazily
// in preference order, so a version is only downloaded when the
// search actually tries it.
type candidateChoice struct {
	installed *installedExtension
	release   *officialRelease
	dev       bool
}

// choices enumerates the version choices for one identity in
// preference order: a satisfying installed copy first, then stable
// releases from highest to lowest, then prereleases, then the
// development snapshot when no release exists. identity is the full
// manifest name a requirement declared, or "" for the root, whose
// identity the chosen candidate establishes.
func (resolver *dependencyResolver) choices(
	identity, short string, constraints []dependencyConstraint, root bool,
) ([]candidateChoice, error) {
	var choices []candidateChoice
	if !root {
		if installed := resolver.installedByIdentity[identity]; installed != nil &&
			installed.status.Supported &&
			satisfiesConstraints(constraints, installed.status.Manifest.Version) {
			choices = append(choices, candidateChoice{installed: installed})
		}
	}

	releases := resolver.releasesByName[short]
	if len(releases) == 0 {
		return append(choices, candidateChoice{dev: true}), nil
	}
	var satisfying []officialRelease
	for _, release := range releases {
		if root || satisfiesConstraints(constraints, release.version) {
			satisfying = append(satisfying, release)
		}
	}
	if len(satisfying) == 0 {
		if len(choices) > 0 {
			return choices, nil
		}
		versions := make([]string, len(releases))
		for i, release := range releases {
			versions[i] = release.version
		}
		return nil, incompatibleError(constraints, fmt.Sprintf(
			"official %s version(s) %s", short, strings.Join(versions, ", ")))
	}
	// Stable releases first. A prerelease only wins when no stable
	// release satisfies the restrictions and the runtime
	// compatibility, or a restriction explicitly names a prerelease.
	ordered := append([]officialRelease(nil), satisfying...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return preferredRelease(ordered[i], ordered[j])
	})
	if !prereleaseRequested(constraints) {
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
	for i := range ordered {
		choices = append(choices, candidateChoice{release: &ordered[i]})
	}
	return choices, nil
}

// materialize turns one choice into a plan node, downloading and
// staging it when needed. A choice that turns out not to be this
// extension (its manifest declares a different name), to declare a
// compatibility the runtime does not support, or to be blocked by
// a foreign install directory is a skip: the search tries the next
// choice and reports the skip only when nothing works. Download
// and validation failures are hard errors, not skips: a corrupt
// highest release must not silently install a lower one.
func (resolver *dependencyResolver) materialize(
	ctx context.Context, choice candidateChoice, identity, short string,
	constraints []dependencyConstraint, root bool,
) (node *planNode, skipErr, err error) {
	if choice.installed != nil {
		return &planNode{
			identity: identity, short: short,
			manifest:  choice.installed.status.Manifest,
			installed: choice.installed,
		}, nil, nil
	}
	if choice.dev {
		return resolver.materializeDev(ctx, identity, short, constraints, root)
	}
	node, err = resolver.stageReleaseNode(ctx, short, *choice.release)
	if err != nil {
		var unsupported *unsupportedCompatibilityError
		if errors.As(err, &unsupported) {
			return nil, resolver.compatibilityError(
				identity, short, constraints, unsupported.manifest), nil
		}
		return nil, nil, err
	}
	if identity != "" && node.identity != identity {
		return nil, fmt.Errorf(
			"%s, but official %s %s declares %s, not that name",
			describeConstraints(constraints), short,
			choice.release.version, node.identity), nil
	}
	node.root = root
	if err := resolver.place(node, identity, constraints); err != nil {
		return nil, err, nil
	}
	return node, nil, nil
}

// materializeDev stages the development snapshot choice, used only
// when the official repository has no release for the short name.
func (resolver *dependencyResolver) materializeDev(
	ctx context.Context, identity, short string,
	constraints []dependencyConstraint, root bool,
) (node *planNode, skipErr, err error) {
	catalog, err := resolver.devCatalog(ctx)
	if err != nil {
		return nil, nil, err
	}
	if _, found := catalog.entry(short); !found {
		if root {
			return nil, resolver.rootNotFoundError(short, catalog), nil
		}
		return nil, fmt.Errorf(
			"%s, but %s was not found in the official repository",
			describeConstraints(constraints), identity), nil
	}
	if manifest, known := catalog.manifests[short]; known && !root {
		if manifest.Name != identity {
			return nil, fmt.Errorf(
				"%s, but official %s on %s declares %s, not that name",
				describeConstraints(constraints), short, OfficialBranch, manifest.Name), nil
		}
		if !satisfiesConstraints(constraints, manifest.Version) {
			return nil, incompatibleError(constraints, fmt.Sprintf(
				"official %s on %s is version %s", short, OfficialBranch, manifest.Version)), nil
		}
	}
	node, err = resolver.stageDevNode(ctx, short)
	if err != nil {
		var unsupported *unsupportedCompatibilityError
		if errors.As(err, &unsupported) {
			return nil, resolver.compatibilityError(
				identity, short, constraints, unsupported.manifest), nil
		}
		return nil, nil, err
	}
	if identity != "" && node.identity != identity {
		return nil, fmt.Errorf(
			"%s, but official %s on %s declares %s, not that name",
			describeConstraints(constraints), short, OfficialBranch, node.identity), nil
	}
	node.root = root
	if err := resolver.place(node, identity, constraints); err != nil {
		return nil, err, nil
	}
	return node, nil, nil
}

func prereleaseRequested(constraints []dependencyConstraint) bool {
	for _, constraint := range constraints {
		if isPrerelease(constraint.requirement.Version) {
			return true
		}
	}
	return false
}

func (resolver *dependencyResolver) compatibilityError(
	identity, short string, constraints []dependencyConstraint, manifest Manifest,
) error {
	if len(constraints) == 0 {
		return fmt.Errorf(
			"official extension %s declares compatibility %d, which runtime compatibility %d does not support",
			short, manifest.Compatibility, CurrentCompatibility)
	}
	return fmt.Errorf(
		"%s, but %s %s declares compatibility %d, which runtime compatibility %d does not support",
		describeConstraints(constraints), identity, manifest.Version,
		manifest.Compatibility, CurrentCompatibility)
}

// place decides where a staged candidate would install and refuses
// a directory already holding a different or invalid extension
// unless force replaces it. Replacing an installed copy of the
// same identity keeps its directory, even when it differs from the
// official short name.
func (resolver *dependencyResolver) place(
	node *planNode, identity string, constraints []dependencyConstraint,
) error {
	if node.root {
		node.staged.target = filepath.Join(resolver.dir, node.short)
		return nil
	}
	if installed := resolver.installedByIdentity[identity]; installed != nil {
		node.staged.target = installed.path
		return nil
	}
	node.staged.target = filepath.Join(resolver.dir, node.short)
	occupant, exists := resolver.installedByDir[node.short]
	if !exists {
		return nil
	}
	if occupant.err != nil {
		if resolver.force {
			return nil
		}
		return fmt.Errorf(
			"%s, but %s is already present at %s and its manifest is invalid: %v; pass --force to replace it",
			describeConstraints(constraints), node.short, occupant.path, occupant.err)
	}
	if occupant.status.Manifest.Name != identity {
		if resolver.force {
			return nil
		}
		return fmt.Errorf(
			"%s, but %s already holds extension %s; pass --force to replace it",
			describeConstraints(constraints), occupant.path,
			occupant.status.Manifest.Name)
	}
	return nil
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
	ctx context.Context, short string, release officialRelease,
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
	return stagedNode(short, staged)
}

func (resolver *dependencyResolver) stageDevNode(
	ctx context.Context, short string,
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
	return stagedNode(short, staged)
}

type unsupportedCompatibilityError struct {
	manifest Manifest
}

func (e *unsupportedCompatibilityError) Error() string {
	return fmt.Sprintf(
		"extension %s %s declares compatibility %d, which runtime compatibility %d does not support",
		e.manifest.Name, e.manifest.Version,
		e.manifest.Compatibility, CurrentCompatibility)
}

// stagedNode wraps a staged download as a plan candidate. The same
// staged extension backs every branch that chooses it; place sets
// its target, which is the same for every branch choosing the same
// identity.
func stagedNode(short string, staged *stagedExtension) (*planNode, error) {
	manifest := staged.status.Manifest
	if !staged.status.Supported {
		return nil, &unsupportedCompatibilityError{manifest: manifest}
	}
	return &planNode{
		identity: manifest.Name, short: short,
		manifest: manifest, staged: staged,
	}, nil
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
