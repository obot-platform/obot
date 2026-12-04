package recovery_test

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"testing"

	"github.com/obot-platform/obot/pkg/recovery"
	"github.com/obot-platform/obot/pkg/recovery/recoverytest"
	"github.com/stretchr/testify/require"
)

func TestParsePublicKeys(t *testing.T) {
	first := recoverytest.KeyFromSeed("first").Public().(ed25519.PublicKey)
	second := recoverytest.KeyFromSeed("second").Public().(ed25519.PublicKey)
	firstID, err := recovery.KeyID(first)
	require.NoError(t, err)
	secondID, err := recovery.KeyID(second)
	require.NoError(t, err)

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	ecDER, err := x509.MarshalPKIXPublicKey(&ecKey.PublicKey)
	require.NoError(t, err)

	tests := []struct {
		name    string
		entries []string
		want    map[string]ed25519.PublicKey
		wantErr bool
	}{
		{
			name:    "none",
			entries: nil,
			want:    map[string]ed25519.PublicKey{},
		},
		{
			name:    "two keys",
			entries: []string{recoverytest.EncodePublicKey(first), " " + recoverytest.EncodePublicKey(second) + " "},
			want: map[string]ed25519.PublicKey{
				firstID:  first,
				secondID: second,
			},
		},
		{
			name:    "duplicate and empty entries",
			entries: []string{recoverytest.EncodePublicKey(first), "", recoverytest.EncodePublicKey(first)},
			want: map[string]ed25519.PublicKey{
				firstID: first,
			},
		},
		{
			name:    "only blank entries",
			entries: []string{"", " "},
			wantErr: true,
		},
		{
			name:    "not an Ed25519 key",
			entries: []string{base64.StdEncoding.EncodeToString(ecDER)},
			wantErr: true,
		},
		{
			name:    "not base64",
			entries: []string{"not base64!"},
			wantErr: true,
		},
		{
			name:    "not DER",
			entries: []string{base64.StdEncoding.EncodeToString([]byte("garbage"))},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := recovery.ParsePublicKeys(tt.entries)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestKeyFromSeedIsDeterministic(t *testing.T) {
	require.Equal(t, recoverytest.KeyFromSeed("seed"), recoverytest.KeyFromSeed("seed"))
	require.NotEqual(t, recoverytest.KeyFromSeed("seed"), recoverytest.KeyFromSeed("other seed"))
}
