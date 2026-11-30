package v1

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEditRepoRequest_validate(t *testing.T) {
	ptr := func(s string) *string { return &s }

	tests := []struct {
		name    string
		req     editRepoRequest
		wantErr string
	}{
		{name: "nothing to change", req: editRepoRequest{}},
		{
			name: "every field",
			req: editRepoRequest{
				Name:          ptr("my-repo_1.0"),
				Description:   ptr("A repository."),
				Website:       ptr("https://example.com"),
				DefaultBranch: ptr("main"),
			},
		},
		{name: "empty description", req: editRepoRequest{Description: ptr("")}},
		{name: "empty website", req: editRepoRequest{Website: ptr("")}},
		{name: "longest name", req: editRepoRequest{Name: ptr(strings.Repeat("a", 100))}},
		{name: "longest description", req: editRepoRequest{Description: ptr(strings.Repeat("好", 512))}},

		{name: "empty name", req: editRepoRequest{Name: ptr("")}, wantErr: "name must not be empty"},
		{name: "long name", req: editRepoRequest{Name: ptr(strings.Repeat("a", 101))}, wantErr: "name must be at most 100 characters long"},
		{name: "name with a space", req: editRepoRequest{Name: ptr("a b")}, wantErr: "name must only contain"},
		{name: "name with a slash", req: editRepoRequest{Name: ptr("a/b")}, wantErr: "name must only contain"},
		{name: "name with a non-ASCII letter", req: editRepoRequest{Name: ptr("仓库")}, wantErr: "name must only contain"},
		{name: "long description", req: editRepoRequest{Description: ptr(strings.Repeat("a", 513))}, wantErr: "description must be at most 512 characters long"},
		{name: "website without a scheme", req: editRepoRequest{Website: ptr("example.com")}, wantErr: "website must be an HTTP or HTTPS URL"},
		{name: "website that runs script", req: editRepoRequest{Website: ptr("javascript:alert(1)")}, wantErr: "website must be an HTTP or HTTPS URL"},
		{name: "website of another protocol", req: editRepoRequest{Website: ptr("ftp://example.com")}, wantErr: "website must be an HTTP or HTTPS URL"},
		{name: "long website", req: editRepoRequest{Website: ptr("https://example.com/" + strings.Repeat("a", 100))}, wantErr: "website must be at most 100 characters long"},
		{name: "empty default branch", req: editRepoRequest{DefaultBranch: ptr("")}, wantErr: "default_branch must not be empty"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.req.validate()
			if test.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			if assert.Error(t, err) {
				assert.Contains(t, err.Error(), test.wantErr)
			}
		})
	}
}
