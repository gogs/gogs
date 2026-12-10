package git

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCommit_Submodule(t *testing.T) {
	ctx := context.Background()

	c, err := testrepo.CatFileCommit(ctx, "4e59b72440188e7c2578299fc28ea425fbe9aece")
	if err != nil {
		t.Fatal(err)
	}

	mod, err := c.Submodule(ctx, "gogs/docs-api")
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, "gogs/docs-api", mod.Name)
	assert.Equal(t, "https://github.com/gogs/docs-api.git", mod.URL)
	assert.Equal(t, "6b08f76a5313fa3d26859515b30aa17a5faa2807", mod.Commit)

	_, err = c.Submodule(ctx, "404")
	assert.Equal(t, ErrSubmoduleNotExist, err)
}

func TestInferSubmoduleURL(t *testing.T) {
	tests := []struct {
		name      string
		submodule *Submodule
		expURL    string
	}{
		{
			name: "HTTPS URL",
			submodule: &Submodule{
				URL:    "https://github.com/gogs/docs-api.git",
				Commit: "6b08f76a5313fa3d26859515b30aa17a5faa2807",
			},
			expURL: "https://github.com/gogs/docs-api/commit/6b08f76a5313fa3d26859515b30aa17a5faa2807",
		},
		{
			name: "SSH URL with port",
			submodule: &Submodule{
				URL:    "ssh://user@github.com:22/gogs/docs-api.git",
				Commit: "6b08f76a5313fa3d26859515b30aa17a5faa2807",
			},
			expURL: "http://github.com/gogs/docs-api/commit/6b08f76a5313fa3d26859515b30aa17a5faa2807",
		},
		{
			name: "SSH URL in SCP syntax",
			submodule: &Submodule{
				URL:    "git@github.com:gogs/docs-api.git",
				Commit: "6b08f76a5313fa3d26859515b30aa17a5faa2807",
			},
			expURL: "http://github.com/gogs/docs-api/commit/6b08f76a5313fa3d26859515b30aa17a5faa2807",
		},
		{
			name: "relative path",
			submodule: &Submodule{
				URL:    "../repo2.git",
				Commit: "6b08f76a5313fa3d26859515b30aa17a5faa2807",
			},
			expURL: "https://gogs.example.com/user/repo/../repo2/commit/6b08f76a5313fa3d26859515b30aa17a5faa2807",
		},
		{
			name: "bad URL",
			submodule: &Submodule{
				URL:    "ftp://example.com",
				Commit: "6b08f76a5313fa3d26859515b30aa17a5faa2807",
			},
			expURL: "ftp://example.com",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expURL, InferSubmoduleURL("https://gogs.example.com/user/repo", test.submodule))
		})
	}
}

func TestInferSubmoduleURLSameInstance(t *testing.T) {
	tests := []struct {
		name   string
		base   string
		remote string
		want   string
	}{
		{"SSH port", "https://gogs.example.com/user/repo", "ssh://git@gogs.example.com:2222/team/project.git", "https://gogs.example.com/team/project/commit/abc123"},
		{"web port", "https://gogs.example.com:8443/user/repo", "ssh://git@gogs.example.com:22/team/project.git", "https://gogs.example.com:8443/team/project/commit/abc123"},
		{"deployment prefix", "https://gogs.example.com/code/user/repo", "ssh://git@gogs.example.com/team/project.git", "https://gogs.example.com/code/team/project/commit/abc123"},
		{"SCP numeric namespace", "https://gogs.example.com/code/user/repo", "git@gogs.example.com:2222/project.git", "https://gogs.example.com/code/2222/project/commit/abc123"},
		{"escaped path", "https://gogs.example.com/code/user/repo", "ssh://git@gogs.example.com:2222/team/project%23notes.git", "https://gogs.example.com/code/team/project%23notes/commit/abc123"},
		{"case insensitive host", "https://GOGS.example.com/user/repo/", "ssh://git@gogs.example.com:2222/team/project.git", "https://GOGS.example.com/team/project/commit/abc123"},
		{"external SSH unchanged", "https://gogs.example.com/code/user/repo", "ssh://git@elsewhere.example.com:2222/team/project.git", "http://elsewhere.example.com/team/project/commit/abc123"},
		{"HTTP unchanged", "https://gogs.example.com/code/user/repo", "http://gogs.example.com/team/project.git", "http://gogs.example.com/team/project/commit/abc123"},
		{"same IPv6 host", "https://[2001:db8::1]:8443/code/user/repo", "ssh://git@[2001:db8::1]:2222/team/project.git", "https://[2001:db8::1]:8443/code/team/project/commit/abc123"},
		{"host suffix is external", "https://gogs.example.com/user/repo", "ssh://git@gogs.example.com.other:2222/team/project.git", "http://gogs.example.com.other/team/project/commit/abc123"},
		{"invalid base uses fallback", "http://bad%host/user/repo", "ssh://git@gogs.example.com:2222/team/project.git", "http://gogs.example.com/team/project/commit/abc123"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, InferSubmoduleURL(test.base, &Submodule{URL: test.remote, Commit: "abc123"}))
		})
	}
}
