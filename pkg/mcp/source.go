package mcp

import (
	"strings"
)

const (
	// ObotCatalogSourceID identifies catalog resources addressed by their stored ID.
	ObotCatalogSourceID = "obot"
)

func SourceIDForURL(sourceURL string) string {
	sourceURL = strings.TrimPrefix(sourceURL, "https://")
	sourceURL = strings.TrimPrefix(sourceURL, "http://")
	sourceURL = strings.TrimRight(sourceURL, "/")
	return sourceURL
}
