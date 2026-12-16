package operations

import (
	"regexp"

	"github.com/obot-platform/obot/apiclient/types"
)

var (
	envVarRegex = regexp.MustCompile(`\${([^}]+)}`)
)

// ExtractEnvVars returns the names referenced as ${NAME} in text.
func ExtractEnvVars(text string) []string {
	if text == "" {
		return nil
	}

	matches := envVarRegex.FindAllStringSubmatch(text, -1)

	vars := make([]string, 0, len(matches))
	for _, match := range matches {
		if len(match) > 1 {
			vars = append(vars, match[1])
		}
	}

	return vars
}

// AddExtractedEnvVarsToCatalogEntryManifest adds config items for undeclared ${VAR} references, as the REST API shows them.
func AddExtractedEnvVarsToCatalogEntryManifest(manifest *types.MCPServerCatalogEntryManifest) {
	if manifest == nil {
		return
	}
	// Keep track of existing env vars in the manifest to avoid duplicates
	existing := make(map[string]struct{})
	for _, env := range manifest.Config {
		existing[env.Key] = struct{}{}
	}

	// Extract variables based on runtime type
	var toExtract []string

	switch manifest.Runtime {
	case types.RuntimeUVX:
		if manifest.UVXConfig != nil {
			toExtract = append(toExtract, manifest.UVXConfig.Command)
			if len(manifest.UVXConfig.Args) > 0 {
				toExtract = append(toExtract, manifest.UVXConfig.Args...)
			}
		}
	case types.RuntimeNPX:
		if manifest.NPXConfig != nil && len(manifest.NPXConfig.Args) > 0 {
			toExtract = append(toExtract, manifest.NPXConfig.Args...)
		}
	case types.RuntimeContainerized:
		if manifest.ContainerizedConfig != nil {
			toExtract = append(toExtract, manifest.ContainerizedConfig.Command)
			if len(manifest.ContainerizedConfig.Args) > 0 {
				toExtract = append(toExtract, manifest.ContainerizedConfig.Args...)
			}
		}
	case types.RuntimeRemote:
		if manifest.RemoteConfig != nil {
			toExtract = append(toExtract, manifest.RemoteConfig.URLTemplate)
		}
	}

	for _, v := range toExtract {
		for _, env := range ExtractEnvVars(v) {
			if _, exists := existing[env]; !exists {
				if manifest.Runtime != types.RuntimeRemote {
					manifest.Config = append(manifest.Config, types.MCPConfig{
						Name:        env,
						Key:         env,
						Description: "Automatically detected variable",
						Sensitive:   true,
						Required:    true,
						Usage:       types.Env,
					})
				} else if manifest.RemoteConfig != nil {
					manifest.Config = append(manifest.Config, types.MCPConfig{
						Name:        env,
						Key:         env,
						Description: "Automatically detected variable",
						Sensitive:   false,
						Required:    true,
						Usage:       types.Header,
					})
				}
			}
		}
	}
}

// WithoutOpenAPISchema omits the stored snapshot from API responses. Clients
// never use it, and it can be up to 1 MiB per entry or server.
func WithoutOpenAPISchema(config *types.OpenAPIRuntimeConfig) *types.OpenAPIRuntimeConfig {
	if config == nil || config.Schema == nil {
		return config
	}
	c := *config
	c.Schema = nil
	return &c
}
