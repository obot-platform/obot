// Package imageregistry points Obot's own images at a private registry that mirrors them.
package imageregistry

import (
	"fmt"
	"strings"

	"github.com/distribution/reference"
)

const (
	// obotImagePrefix is where Obot publishes its images.
	obotImagePrefix = "ghcr.io/obot-platform/"
)

// Validate returns an error unless registry is empty or a registry host with an optional path.
// Without a host, such as registry/example, every rewritten image would resolve to Docker Hub.
func Validate(registry string) error {
	registry = strings.TrimRight(registry, "/")
	if registry == "" {
		return nil
	}
	named, err := reference.ParseNormalizedNamed(registry + "/obot-platform/image")
	if err != nil {
		return fmt.Errorf("invalid image registry %q: %w", registry, err)
	}
	if host, _, _ := strings.Cut(registry, "/"); reference.Domain(named) != host {
		return fmt.Errorf("image registry %q must start with a registry host, such as registry.example.com or mirror:5000", registry)
	}
	return nil
}

// Rewrite returns image pulled from registry instead of ghcr.io when it's one of Obot's images, keeping its path and tag
// or digest: with registry.example.com/mirror, ghcr.io/obot-platform/x:v1 becomes
// registry.example.com/mirror/obot-platform/x:v1.
// Other images, and every image when registry is empty, are returned as they are.
func Rewrite(image, registry string) string {
	registry = strings.TrimRight(registry, "/")
	if registry == "" || !strings.HasPrefix(image, obotImagePrefix) {
		return image
	}
	return registry + "/" + strings.TrimPrefix(image, "ghcr.io/")
}
