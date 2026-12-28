package skillrepository

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obot-platform/obot/pkg/skillformat"
)

// marketplaceManifest holds the parts of a Claude Code .claude-plugin/marketplace.json that
// determine which directories hold skills. See https://code.claude.com/docs/en/plugins/marketplace-reference.
type marketplaceManifest struct {
	Metadata struct {
		PluginRoot string `json:"pluginRoot"`
	} `json:"metadata"`
	Plugins []marketplacePlugin `json:"plugins"`
}

type marketplacePlugin struct {
	Name string `json:"name"`
	// Source is a path string for a plugin inside the marketplace repository, or an object for a remote one.
	Source json.RawMessage `json:"source"`
	Skills stringOrSlice   `json:"skills"`
}

// pluginManifest holds the parts of a plugin's .claude-plugin/plugin.json that name extra skill directories.
type pluginManifest struct {
	Skills stringOrSlice `json:"skills"`
}

// stringOrSlice accepts a JSON string or array of strings, as manifest path fields do.
type stringOrSlice []string

func (s *stringOrSlice) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*s = nil
		return nil
	}
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*s = stringOrSlice{single}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return fmt.Errorf("expected a string or an array of strings")
	}
	*s = many
	return nil
}

// readManifestFile decodes the JSON file at relPath under baseDir into v. A missing file reports found=false
// without an error. The file must be a regular file, not a symlink, and at most maxSkillMDBytes long.
func readManifestFile(baseDir, relPath string, v any) (bool, error) {
	filePath := filepath.Join(baseDir, filepath.FromSlash(relPath))
	info, err := os.Lstat(filePath)
	if os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("failed to inspect %s: %w", relPath, err)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s must be a regular file", relPath)
	}
	// Reject symlinked parent directories (e.g. a linked .claude-plugin/) that could point outside the clone.
	realBase, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		return false, fmt.Errorf("failed to resolve %s: %w", relPath, err)
	}
	if realFile, err := filepath.EvalSymlinks(filePath); err != nil || realFile != filepath.Join(realBase, filepath.FromSlash(relPath)) {
		return false, fmt.Errorf("%s must not be reached through a symbolic link", relPath)
	}

	f, err := os.Open(filePath)
	if err != nil {
		return false, fmt.Errorf("failed to read %s: %w", relPath, err)
	}
	defer f.Close()

	content, err := io.ReadAll(io.LimitReader(f, maxSkillMDBytes+1))
	if err != nil {
		return false, fmt.Errorf("failed to read %s: %w", relPath, err)
	}
	if len(content) > maxSkillMDBytes {
		return false, fmt.Errorf("%s exceeds maximum size of %d bytes", relPath, maxSkillMDBytes)
	}
	if err := json.Unmarshal(content, v); err != nil {
		return false, fmt.Errorf("failed to parse %s: %w", relPath, err)
	}
	return true, nil
}

// resolveRepoDir joins relPath onto baseDir and requires the result to be a directory inside repoRoot after
// symlinks are resolved. The returned path is not symlink-resolved, so it stays relative-able to repoRoot.
func resolveRepoDir(repoRoot, relPath string) (string, error) {
	return resolveDirWithin(repoRoot, repoRoot, relPath)
}

func resolveDirWithin(repoRoot, baseDir, relPath string) (string, error) {
	joined, err := safeJoinWithin(baseDir, relPath)
	if err != nil {
		return "", err
	}

	// safeJoinWithin is lexical. Reject any symlinked component: one could point outside the clone, and the
	// scanner and installer skip or refuse symlinked skill directories anyway.
	realRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return "", fmt.Errorf("failed to resolve repository root: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", fmt.Errorf("failed to access %q: %w", relPath, err)
	}
	repoRel, err := filepath.Rel(repoRoot, joined)
	if err != nil || realPath != filepath.Join(realRoot, repoRel) {
		return "", fmt.Errorf("path %q must not contain symbolic links or escape the repository root", relPath)
	}

	info, err := os.Stat(realPath)
	if err != nil {
		return "", fmt.Errorf("failed to access %q: %w", relPath, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("path %q is not a directory", relPath)
	}
	return joined, nil
}

// pluginSourcePath returns the repository-relative directory of a marketplace plugin. local is false for
// object sources (github, url, git-subdir, npm, ...), which live outside the repository.
func pluginSourcePath(source json.RawMessage, pluginRoot string) (string, bool, error) {
	var s string
	if err := json.Unmarshal(source, &s); err != nil {
		var obj map[string]any
		if json.Unmarshal(source, &obj) == nil {
			return "", false, nil
		}
		return "", false, fmt.Errorf("source must be a path string or a source object")
	}

	switch {
	case s == "." || s == "./":
		return ".", true, nil
	case strings.HasPrefix(s, "./"):
		return s, true, nil
	case s != "" && !strings.Contains(s, "/") && pluginRoot != "":
		return path.Join(pluginRoot, s), true, nil
	}
	return "", false, fmt.Errorf("unsupported source path %q: use a ./ path, or a bare name with metadata.pluginRoot", s)
}

// marketplaceSkillDirectories returns the sorted skill directories reached through the local plugins of
// .claude-plugin/marketplace.json. found is false when the repository has no marketplace manifest. A plugin
// that cannot be read is skipped and described in warnings, as Claude Code fails only that plugin; an
// unreadable or invalid marketplace.json is an error.
func marketplaceSkillDirectories(repoRoot string) (dirs, warnings []string, found bool, err error) {
	var manifest marketplaceManifest
	found, err = readManifestFile(repoRoot, ".claude-plugin/marketplace.json", &manifest)
	if err != nil {
		return nil, nil, false, fmt.Errorf("invalid .claude-plugin/marketplace.json: %w", err)
	}
	if !found {
		return nil, nil, false, nil
	}
	// plugins is required. A missing or null value decodes to nil (an empty array does not), and indexing
	// nothing would prune every skill of the source without a sync error.
	if manifest.Plugins == nil {
		return nil, nil, false, fmt.Errorf("invalid .claude-plugin/marketplace.json: plugins must be an array")
	}

	seen := map[string]struct{}{}
	for _, plugin := range manifest.Plugins {
		pluginDirs, err := pluginSkillDirectories(repoRoot, manifest.Metadata.PluginRoot, plugin)
		if err != nil {
			slog.Warn("skipping marketplace plugin", "plugin", plugin.Name, "error", err)
			warnings = append(warnings, fmt.Sprintf("skipped marketplace plugin %q: %v", plugin.Name, err))
			continue
		}
		for _, dir := range pluginDirs {
			seen[dir] = struct{}{}
		}
	}

	return slices.Sorted(maps.Keys(seen)), warnings, true, nil
}

// pluginSkillDirectories mirrors how Claude Code finds a plugin's skills: the default skills/ directory plus
// any skills paths from the marketplace entry or plugin.json, or a SKILL.md at the plugin root when none exist.
func pluginSkillDirectories(repoRoot, pluginRoot string, plugin marketplacePlugin) ([]string, error) {
	sourcePath, local, err := pluginSourcePath(plugin.Source, pluginRoot)
	if err != nil {
		return nil, err
	}
	if !local {
		slog.Info("skipping marketplace plugin with a remote source", "plugin", plugin.Name)
		return nil, nil
	}

	pluginDir, err := resolveRepoDir(repoRoot, sourcePath)
	if err != nil {
		return nil, err
	}

	var pluginJSON pluginManifest
	if _, err := readManifestFile(pluginDir, ".claude-plugin/plugin.json", &pluginJSON); err != nil {
		return nil, err
	}

	var candidates []string
	// A symlinked default skills/ goes through resolveDirWithin so it fails like a symlinked declared path.
	if info, err := os.Lstat(filepath.Join(pluginDir, "skills")); err == nil && (info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		dir, err := resolveDirWithin(repoRoot, pluginDir, "skills")
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, dir)
	}
	for _, declared := range slices.Concat(plugin.Skills, pluginJSON.Skills) {
		dir, err := resolveDirWithin(repoRoot, pluginDir, declared)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, dir)
	}
	if len(candidates) == 0 {
		if hasSkillFile(pluginDir) {
			return []string{pluginDir}, nil
		}
	}

	var result []string
	for _, candidate := range candidates {
		dirs, err := skillsDirEntries(candidate)
		if err != nil {
			return nil, err
		}
		result = append(result, dirs...)
	}
	return result, nil
}

// skillsDirEntries lists skills one level deep, as Claude Code does: dir itself if it holds a SKILL.md,
// otherwise each immediate subdirectory that does. Deeper SKILL.md files (fixtures, copies) are ignored.
func skillsDirEntries(dir string) ([]string, error) {
	if hasSkillFile(dir) {
		return []string{dir}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to list %s: %w", dir, err)
	}
	var result []string
	for _, entry := range entries {
		child := filepath.Join(dir, entry.Name())
		// entry.IsDir is false for symlinks, so linked skill directories are skipped like in the full scan.
		if entry.IsDir() && hasSkillFile(child) {
			result = append(result, child)
		}
	}
	return result, nil
}

func hasSkillFile(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, skillformat.SkillMainFile))
	return err == nil && info.Mode().IsRegular()
}
