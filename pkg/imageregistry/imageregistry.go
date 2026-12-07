// Package imageregistry points Obot's own images at a private registry that mirrors them.
package imageregistry

import (
	"fmt"
	"strings"

	"github.com/distribution/reference"
)

const (
	obotImagePrefix = "ghcr.io/obot-platform/"
)

// Validate requires registry to start with a host. Without one, such as registry/example, images resolve to Docker Hub.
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

// Rewrite points Obot's ghcr.io images at registry: ghcr.io/obot-platform/x:v1 becomes <registry>/obot-platform/x:v1.
func Rewrite(image, registry string) string {
	registry = strings.TrimRight(registry, "/")
	if registry == "" || !strings.HasPrefix(image, obotImagePrefix) {
		return image
	}
	return registry + "/" + strings.TrimPrefix(image, "ghcr.io/")
}
