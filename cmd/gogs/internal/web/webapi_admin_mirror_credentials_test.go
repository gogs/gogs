package web

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseMirrorCredential(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		addr                       string
		username, password, domain string
		ok                         bool
	}{
		{
			name:     "credentials with port",
			addr:     "https://alice:s3cr3t@gitlab.corp.local:8443/ops/demo.git",
			username: "alice", password: "s3cr3t", domain: "gitlab.corp.local:8443", ok: true,
		},
		{
			name:     "encoded password",
			addr:     "https://alice:p%40ss%3Aword@gitlab.corp.local/ops/demo.git",
			username: "alice", password: "p@ss:word", domain: "gitlab.corp.local", ok: true,
		},
		{
			name:     "no credentials",
			addr:     "https://gitlab.corp.local/ops/demo.git",
			username: "", password: "", domain: "gitlab.corp.local", ok: true,
		},
		{
			name:     "username without password",
			addr:     "https://token@gitlab.corp.local/ops/demo.git",
			username: "token", password: "", domain: "gitlab.corp.local", ok: true,
		},
		{
			name: "scp-like ssh address",
			addr: "git@gitlab.corp.local:ops/demo.git",
			ok:   false,
		},
		{
			name: "local path",
			addr: "/srv/gogs-repositories/ops/demo.git",
			ok:   false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			username, password, domain, ok := parseMirrorCredential(tc.addr)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.username, username)
			assert.Equal(t, tc.password, password)
			assert.Equal(t, tc.domain, domain)
		})
	}
}

func TestReplaceMirrorCredential(t *testing.T) {
	for _, tc := range []struct {
		name, addr, username, password, want string
		wantErr                              bool
	}{
		{
			name:     "replace HTTP basic credentials",
			addr:     "https://old:pass@gitlab.corp.local/ops/demo.git",
			username: "newuser",
			password: "p@ss:word",
			want:     "https://newuser:p%40ss%3Aword@gitlab.corp.local/ops/demo.git",
		},
		{
			name:     "add credentials to existing mirror",
			addr:     "https://gitlab.corp.local:8443/ops/demo.git",
			username: "alice",
			password: "secret",
			want:     "https://alice:secret@gitlab.corp.local:8443/ops/demo.git",
		},
		{
			name:     "keep query and fragment",
			addr:     "https://old:pass@gitlab.corp.local/ops/demo.git?foo=bar",
			username: "alice",
			password: "new",
			want:     "https://alice:new@gitlab.corp.local/ops/demo.git?foo=bar",
		},
		{
			name:    "reject local path",
			addr:    "/srv/gogs-repositories/ops/demo.git",
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := replaceMirrorCredential(tc.addr, tc.username, tc.password)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCredentialGroupID(t *testing.T) {
	id := credentialGroupID("alice", "secret", "gitlab.corp.local")
	assert.Len(t, id, 16)
	assert.Equal(t, id, credentialGroupID("alice", "secret", "gitlab.corp.local"))
	assert.NotEqual(t, id, credentialGroupID("alice", "other", "gitlab.corp.local"))
	assert.NotEqual(t, id, credentialGroupID("alice", "secret", "github.com"))
}
