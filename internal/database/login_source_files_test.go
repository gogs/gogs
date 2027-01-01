package database

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/auth"
	"gogs.io/gogs/internal/errx"
)

func TestLoginSourceFiles_GetByID(t *testing.T) {
	store := &loginSourceFiles{
		sources: []*LoginSource{
			{ID: 101},
		},
	}

	t.Run("source does not exist", func(t *testing.T) {
		_, err := store.GetByID(1)
		wantErr := ErrLoginSourceNotExist{args: errx.Args{"id": int64(1)}}
		assert.Equal(t, wantErr, err)
	})

	t.Run("source exists", func(t *testing.T) {
		source, err := store.GetByID(101)
		require.NoError(t, err)
		assert.Equal(t, int64(101), source.ID)
	})
}

func TestLoginSourceFiles_Len(t *testing.T) {
	store := &loginSourceFiles{
		sources: []*LoginSource{
			{ID: 101},
		},
	}

	assert.Equal(t, 1, store.Len())
}

func TestLoginSourceFiles_List(t *testing.T) {
	store := &loginSourceFiles{
		sources: []*LoginSource{
			{ID: 101, IsActived: true},
			{ID: 102, IsActived: false},
		},
	}

	t.Run("list all sources", func(t *testing.T) {
		sources := store.List(ListLoginSourceOptions{})
		assert.Equal(t, 2, len(sources), "number of sources")
	})

	t.Run("list only activated sources", func(t *testing.T) {
		sources := store.List(ListLoginSourceOptions{OnlyActivated: true})
		assert.Equal(t, 1, len(sources), "number of sources")
		assert.Equal(t, int64(101), sources[0].ID)
	})
}

func TestLoginSourceFiles_Update(t *testing.T) {
	store := &loginSourceFiles{
		sources: []*LoginSource{
			{ID: 101, IsActived: true, IsDefault: true},
			{ID: 102, IsActived: false},
		},
		clock: time.Now,
	}

	source102 := &LoginSource{
		ID:        102,
		IsActived: true,
		IsDefault: true,
	}
	store.Update(source102)

	assert.False(t, store.sources[0].IsDefault)

	assert.True(t, store.sources[1].IsActived)
	assert.True(t, store.sources[1].IsDefault)
}

func TestLoadLoginSourceFiles_SAML(t *testing.T) {
	dir := t.TempDir()
	confBody := `id = 201
type = saml
name = Corp SAML
is_activated = true
is_default = false

[config]
idp_metadata_url = https://idp.example.com/metadata.xml
service_provider_issuer = https://gogs.example.com/saml
login_attribute = uid
username_attribute = username
email_attribute = mail
full_name_attribute = displayName
admin_attribute = groups
admin_value = gogs-admins
skip_verify = true
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "saml.conf"), []byte(confBody), 0o600))

	store, err := loadLoginSourceFiles(logx.NewNoopLogger(), dir, time.Now)
	require.NoError(t, err)
	require.Equal(t, 1, store.Len())

	src, err := store.GetByID(201)
	require.NoError(t, err)
	assert.Equal(t, auth.SAML, src.Type)
	assert.Equal(t, "Corp SAML", src.Name)
	assert.True(t, src.IsActived)
	assert.True(t, src.IsSAML())

	cfg := src.SAML()
	assert.Equal(t, "https://idp.example.com/metadata.xml", cfg.IDPMetadataURL)
	assert.Equal(t, "https://gogs.example.com/saml", cfg.ServiceProviderIssuer)
	assert.Equal(t, "uid", cfg.LoginAttribute)
	assert.Equal(t, "username", cfg.UsernameAttribute)
	assert.Equal(t, "mail", cfg.EmailAttribute)
	assert.Equal(t, "displayName", cfg.FullNameAttribute)
	assert.Equal(t, "groups", cfg.AdminAttribute)
	assert.Equal(t, "gogs-admins", cfg.AdminValue)
	assert.True(t, cfg.SkipVerify)
}
