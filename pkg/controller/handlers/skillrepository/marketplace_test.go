package skillrepository

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// writeFile creates rel under root, including any missing parent directories.
func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

func TestStringOrSlice(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    stringOrSlice
		wantErr bool
	}{
		{
			name:  "single string",
			input: `"./a"`,
			want:  stringOrSlice{"./a"},
		},
		{
			name:  "array",
			input: `["./a","./b"]`,
			want:  stringOrSlice{"./a", "./b"},
		},
		{
			name:  "null",
			input: `null`,
			want:  nil,
		},
		{
			name:    "number",
			input:   `3`,
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got stringOrSlice
			err := json.Unmarshal([]byte(tt.input), &got)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPluginSourcePath(t *testing.T) {
	tests := []struct {
		name       string
		source     string
		pluginRoot string
		wantPath   string
		wantLocal  bool
		wantErr    bool
	}{
		{
			name:      "relative path",
			source:    `"./aiup-flyway"`,
			wantPath:  "./aiup-flyway",
			wantLocal: true,
		},
		{
			name:      "marketplace root",
			source:    `"./"`,
			wantPath:  ".",
			wantLocal: true,
		},
		{
			name:       "bare name under pluginRoot",
			source:     `"formatter"`,
			pluginRoot: "./plugins",
			wantPath:   "plugins/formatter",
			wantLocal:  true,
		},
		{
			name:    "bare name without pluginRoot",
			source:  `"formatter"`,
			wantErr: true,
		},
		{
			name:       "nested path without ./ prefix",
			source:     `"team/formatter"`,
			pluginRoot: "./plugins",
			wantErr:    true,
		},
		{
			name:    "empty string",
			source:  `""`,
			wantErr: true,
		},
		{
			name:    "number",
			source:  `3`,
			wantErr: true,
		},
		{
			name:      "remote object source",
			source:    `{"source":"github","repo":"o/r"}`,
			wantLocal: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, local, err := pluginSourcePath(json.RawMessage(tt.source), tt.pluginRoot)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantLocal, local)
			assert.Equal(t, tt.wantPath, got)
		})
	}
}

func TestReadManifestFile(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		var m marketplaceManifest
		found, err := readManifestFile(t.TempDir(), ".claude-plugin/marketplace.json", &m)
		require.NoError(t, err)
		assert.False(t, found)
	})

	t.Run("valid", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, ".claude-plugin/marketplace.json",
			`{"metadata":{"pluginRoot":"./plugins"},"plugins":[{"name":"p","source":"./p","skills":"./extra"}]}`)

		var m marketplaceManifest
		found, err := readManifestFile(root, ".claude-plugin/marketplace.json", &m)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, "./plugins", m.Metadata.PluginRoot)
		require.Len(t, m.Plugins, 1)
		assert.Equal(t, "p", m.Plugins[0].Name)
		assert.Equal(t, stringOrSlice{"./extra"}, m.Plugins[0].Skills)
	})

	t.Run("invalid JSON", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, ".claude-plugin/marketplace.json", `{"plugins":`)

		var m marketplaceManifest
		_, err := readManifestFile(root, ".claude-plugin/marketplace.json", &m)
		require.Error(t, err)
	})

	t.Run("oversized", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, ".claude-plugin/marketplace.json",
			`{"name":"`+strings.Repeat("a", maxSkillMDBytes)+`"}`)

		var m marketplaceManifest
		_, err := readManifestFile(root, ".claude-plugin/marketplace.json", &m)
		require.Error(t, err)
	})

	t.Run("symlink", func(t *testing.T) {
		root := t.TempDir()
		outside := filepath.Join(t.TempDir(), "marketplace.json")
		require.NoError(t, os.WriteFile(outside, []byte(`{"plugins":[]}`), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(root, ".claude-plugin"), 0o755))
		if err := os.Symlink(outside, filepath.Join(root, ".claude-plugin", "marketplace.json")); err != nil {
			t.Skip("symlinks not supported on this platform")
		}

		var m marketplaceManifest
		_, err := readManifestFile(root, ".claude-plugin/marketplace.json", &m)
		require.Error(t, err)
	})

	t.Run("symlinked parent directory", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(outside, "marketplace.json"), []byte(`{"plugins":[]}`), 0o644))
		if err := os.Symlink(outside, filepath.Join(root, ".claude-plugin")); err != nil {
			t.Skip("symlinks not supported on this platform")
		}

		var m marketplaceManifest
		_, err := readManifestFile(root, ".claude-plugin/marketplace.json", &m)
		require.Error(t, err)
	})
}

func TestResolveRepoDir(t *testing.T) {
	t.Run("existing directory", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "a"), 0o755))

		got, err := resolveRepoDir(root, "./a")
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(root, "a"), got)
	})

	t.Run("escapes root", func(t *testing.T) {
		_, err := resolveRepoDir(t.TempDir(), "../x")
		require.Error(t, err)
	})

	t.Run("missing", func(t *testing.T) {
		_, err := resolveRepoDir(t.TempDir(), "./missing")
		require.Error(t, err)
	})

	t.Run("regular file", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "file", "x")

		_, err := resolveRepoDir(root, "./file")
		require.Error(t, err)
	})

	t.Run("symlinked component points outside", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(outside, "inner"), 0o755))
		if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
			t.Skip("symlinks not supported on this platform")
		}

		_, err := resolveRepoDir(root, "./link/inner")
		require.Error(t, err)
	})

	t.Run("symlink to a directory inside the repository", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "real"), 0o755))
		if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "alias")); err != nil {
			t.Skip("symlinks not supported on this platform")
		}

		_, err := resolveRepoDir(root, "./alias")
		require.Error(t, err)
	})
}

func TestBuildSkillsFromMarketplace(t *testing.T) {
	const manifestPath = ".claude-plugin/marketplace.json"

	relPaths := func(t *testing.T, root string) []string {
		t.Helper()
		skills, warnings, err := buildSkillsFromRepository(root, testRepo("repo1", "default"), "abc123", metav1.Now())
		require.NoError(t, err)
		assert.Empty(t, warnings)
		paths := make([]string, 0, len(skills))
		for _, s := range skills {
			paths = append(paths, s.Spec.RelativePath)
		}
		return paths
	}
	skill := func(t *testing.T, root, rel string) {
		t.Helper()
		createSkillDir(t, root, rel, filepath.Base(rel), "desc")
	}

	t.Run("local plugins only, eval copies excluded", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"plugins":[
			{"name":"aiup-flyway","source":"./aiup-flyway"},
			{"name":"aiup-jpa","source":"./aiup-jpa/"}]}`)
		skill(t, root, "aiup-flyway/skills/flyway-schema")
		skill(t, root, "aiup-jpa/skills/jpa-persistence")
		skill(t, root, "evals/case1/layer-skills/flyway-schema")

		assert.Equal(t, []string{"aiup-flyway/skills/flyway-schema", "aiup-jpa/skills/jpa-persistence"}, relPaths(t, root))
	})

	t.Run("root source listed by several plugins is deduplicated", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"plugins":[
			{"name":"one","source":"./","skills":["./skills/a"]},
			{"name":"two","source":"./","skills":["./skills/b"]}]}`)
		skill(t, root, "skills/a")
		skill(t, root, "skills/b")
		skill(t, root, "template/x")

		assert.Equal(t, []string{"skills/a", "skills/b"}, relPaths(t, root))
	})

	t.Run("bare name under pluginRoot", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"metadata":{"pluginRoot":"./plugins"},"plugins":[{"name":"fmt","source":"fmt"}]}`)
		skill(t, root, "plugins/fmt/skills/s")

		assert.Equal(t, []string{"plugins/fmt/skills/s"}, relPaths(t, root))
	})

	t.Run("plugin.json skills paths add to skills/", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"plugins":[{"name":"p","source":"./"}]}`)
		writeFile(t, root, ".claude-plugin/plugin.json", `{"name":"p","skills":"./plugin/skills/"}`)
		skill(t, root, "skills/a")
		skill(t, root, "plugin/skills/b")
		skill(t, root, "test/fixtures/skills/c")

		assert.Equal(t, []string{"plugin/skills/b", "skills/a"}, relPaths(t, root))
	})

	t.Run("declared path is a skill directory", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"plugins":[{"name":"p","source":"./p","skills":"./extra/one"}]}`)
		skill(t, root, "p/extra/one")
		skill(t, root, "p/extra/two")

		assert.Equal(t, []string{"p/extra/one"}, relPaths(t, root))
	})

	t.Run("plugin root SKILL.md", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"plugins":[{"name":"single","source":"./single"}]}`)
		skill(t, root, "single")

		assert.Equal(t, []string{"single"}, relPaths(t, root))
	})

	t.Run("remote sources skipped", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"plugins":[
			{"name":"remote","source":{"source":"github","repo":"o/r"}},
			{"name":"local","source":"./local"}]}`)
		skill(t, root, "local/skills/a")
		skill(t, root, "other/b")

		assert.Equal(t, []string{"local/skills/a"}, relPaths(t, root))
	})

	t.Run("symlinked default skills directory skips the plugin with a warning", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"plugins":[{"name":"p","source":"./p"}]}`)
		skill(t, root, "shared/a")
		require.NoError(t, os.MkdirAll(filepath.Join(root, "p"), 0o755))
		if err := os.Symlink(filepath.Join(root, "shared"), filepath.Join(root, "p", "skills")); err != nil {
			t.Skip("symlinks not supported on this platform")
		}

		skills, warnings, err := buildSkillsFromRepository(root, testRepo("repo1", "default"), "abc123", metav1.Now())
		require.NoError(t, err)
		assert.Empty(t, skills)
		require.Len(t, warnings, 1)
		assert.Contains(t, warnings[0], `"p"`)
	})

	t.Run("only one level below skills directories", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"plugins":[{"name":"p","source":"./p","skills":"./extra"}]}`)
		skill(t, root, "p/skills/flyway-schema")
		skill(t, root, "p/skills/flyway-schema/evals/case1/flyway-schema")
		skill(t, root, "p/skills/group/nested")
		skill(t, root, "p/extra/one")
		skill(t, root, "p/extra/one/fixtures/copy")

		assert.Equal(t, []string{"p/extra/one", "p/skills/flyway-schema"}, relPaths(t, root))
	})

	t.Run("empty plugins", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, manifestPath, `{"plugins":[]}`)
		skill(t, root, "stray")

		assert.Empty(t, relPaths(t, root))
	})

	invalidManifests := []struct {
		name     string
		manifest string
	}{
		{
			name:     "truncated JSON",
			manifest: `{"plugins":`,
		},
		{
			name:     "missing plugins",
			manifest: `{"name":"x","plugin":[{"name":"p","source":"./p"}]}`,
		},
		{
			name:     "null plugins",
			manifest: `{"plugins":null}`,
		},
		{
			name:     "null document",
			manifest: `null`,
		},
	}
	for _, tt := range invalidManifests {
		t.Run("invalid marketplace.json fails: "+tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, manifestPath, tt.manifest)
			skill(t, root, "p/skills/a")

			skills, _, err := buildSkillsFromRepository(root, testRepo("repo1", "default"), "abc123", metav1.Now())
			require.Error(t, err)
			assert.Empty(t, skills)
		})
	}

	brokenPlugins := []struct {
		name   string
		plugin string
	}{
		{
			name:   "source escapes repository",
			plugin: `{"name":"bad","source":"./../outside"}`,
		},
		{
			name:   "missing source directory",
			plugin: `{"name":"bad","source":"./missing"}`,
		},
		{
			name:   "missing declared skills path",
			plugin: `{"name":"bad","source":"./bad","skills":"./nope"}`,
		},
		{
			name:   "bare name without pluginRoot",
			plugin: `{"name":"bad","source":"bad"}`,
		},
		{
			name:   "invalid plugin.json",
			plugin: `{"name":"bad","source":"./badjson"}`,
		},
	}
	for _, tt := range brokenPlugins {
		t.Run(tt.name+" skips only that plugin", func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, manifestPath, `{"plugins":[`+tt.plugin+`,{"name":"good","source":"./good"}]}`)
			writeFile(t, root, "badjson/.claude-plugin/plugin.json", `{"skills":`)
			skill(t, root, "bad/skills/a")
			skill(t, root, "badjson/skills/b")
			skill(t, root, "good/skills/c")

			skills, warnings, err := buildSkillsFromRepository(root, testRepo("repo1", "default"), "abc123", metav1.Now())
			require.NoError(t, err)
			require.Len(t, skills, 1)
			assert.Equal(t, "good/skills/c", skills[0].Spec.RelativePath)
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], `"bad"`)
		})
	}
}
