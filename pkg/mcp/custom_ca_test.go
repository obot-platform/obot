package mcp

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHTTPClientForServerTrustsExtraCACertificate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)

	caFile, caPEM := writeExtraCACertificate(t, server)

	client, err := (&SessionManager{backend: &kubernetesBackend{serviceFQDN: serverURL.Host}}).HTTPClientForServer(
		ServerConfig{URL: server.URL},
		HTTPClientOptions{Timeout: 5 * time.Second},
	)
	require.NoError(t, err)

	response, err := client.Get(server.URL)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusNoContent, response.StatusCode)

	require.FileExists(t, caFile)
	require.NotEmpty(t, caPEM)
}

func TestOpenAPIServerUsesExtraCACertificate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()

	caFile, caPEM := writeExtraCACertificate(t, server)
	config := openAPITestConfig(t, openAPITestServer(), map[string]string{"Authorization": "secret-key"})

	require.FileExists(t, caFile)
	require.Contains(t, config.Env, "SSL_CERT_FILE=/files/openapi-test-OBOT_MCP_EXTRA_CA_CERTS")
	require.Contains(t, config.Env, "NODE_EXTRA_CA_CERTS=/files/openapi-test-OBOT_MCP_EXTRA_CA_CERTS")
	require.Contains(t, config.Env, "REQUESTS_CA_BUNDLE=/files/openapi-test-OBOT_MCP_EXTRA_CA_CERTS")
	require.Contains(t, config.Files, File{
		EnvKey: "OBOT_MCP_EXTRA_CA_CERTS",
		Data:   string(caPEM),
	})
}

func writeExtraCACertificate(t *testing.T, server *httptest.Server) (string, []byte) {
	t.Helper()
	caFile := filepath.Join(t.TempDir(), "extra-ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	require.NoError(t, os.WriteFile(caFile, caPEM, 0o600))
	t.Setenv("OBOT_SERVER_MCP_EXTRA_CA_CERTS", caFile)
	return caFile, caPEM
}
