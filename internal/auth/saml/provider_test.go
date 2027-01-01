package saml

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"encoding/xml"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	crewjamsaml "github.com/crewjam/saml"
	dsig "github.com/russellhaering/goxmldsig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/auth"
	"gogs.io/gogs/internal/conf"
)

func generateRSAKeyPairPEM(t *testing.T) (certPEM, keyPEM string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "sp.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	certBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return string(certBytes), string(keyBytes)
}

func generateECDSAKeyPairPEM(t *testing.T) (certPEM, keyPEM string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "sp-ecdsa.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	certBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return string(certBytes), string(keyBytes)
}

func TestConfig_Validate(t *testing.T) {
	rsaCert, rsaKey := generateRSAKeyPairPEM(t)
	otherCert, _ := generateRSAKeyPairPEM(t)
	ecCert, ecKey := generateECDSAKeyPairPEM(t)

	tests := []struct {
		name      string
		cfg       Config
		wantField string
	}{
		{
			name:      "missing metadata URL",
			cfg:       Config{EmailAttribute: "mail"},
			wantField: "idpMetadataURL",
		},
		{
			name:      "non-HTTP metadata URL",
			cfg:       Config{IDPMetadataURL: "ftp://idp.example.com/metadata", EmailAttribute: "mail"},
			wantField: "idpMetadataURL",
		},
		{
			name:      "missing email attribute",
			cfg:       Config{IDPMetadataURL: "https://idp.example.com/metadata"},
			wantField: "emailAttribute",
		},
		{
			name: "admin attribute without admin value",
			cfg: Config{
				IDPMetadataURL: "https://idp.example.com/metadata",
				EmailAttribute: "mail",
				AdminAttribute: "groups",
			},
			wantField: "adminValue",
		},
		{
			name: "admin value without admin attribute",
			cfg: Config{
				IDPMetadataURL: "https://idp.example.com/metadata",
				EmailAttribute: "mail",
				AdminValue:     "gogs-admins",
			},
			wantField: "adminAttribute",
		},
		{
			name: "certificate without private key",
			cfg: Config{
				IDPMetadataURL:             "https://idp.example.com/metadata",
				EmailAttribute:             "mail",
				ServiceProviderCertificate: rsaCert,
			},
			wantField: "serviceProviderPrivateKey",
		},
		{
			name: "private key without certificate",
			cfg: Config{
				IDPMetadataURL:            "https://idp.example.com/metadata",
				EmailAttribute:            "mail",
				ServiceProviderPrivateKey: rsaKey,
			},
			wantField: "serviceProviderCertificate",
		},
		{
			name: "mismatched certificate and key",
			cfg: Config{
				IDPMetadataURL:             "https://idp.example.com/metadata",
				EmailAttribute:             "mail",
				ServiceProviderCertificate: otherCert,
				ServiceProviderPrivateKey:  rsaKey,
			},
			wantField: "serviceProviderPrivateKey",
		},
		{
			name: "valid unsigned config",
			cfg: Config{
				IDPMetadataURL: "https://idp.example.com/metadata",
				EmailAttribute: "mail",
			},
		},
		{
			name: "valid RSA signed config",
			cfg: Config{
				IDPMetadataURL:             "https://idp.example.com/metadata",
				EmailAttribute:             "mail",
				ServiceProviderCertificate: rsaCert,
				ServiceProviderPrivateKey:  rsaKey,
				AdminAttribute:             "groups",
				AdminValue:                 "admins",
			},
		},
		{
			name: "valid ECDSA signed config",
			cfg: Config{
				IDPMetadataURL:             "https://idp.example.com/metadata",
				EmailAttribute:             "mail",
				ServiceProviderCertificate: ecCert,
				ServiceProviderPrivateKey:  ecKey,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if tc.wantField == "" {
				require.NoError(t, err)
				return
			}
			var valErr *ValidationError
			require.ErrorAs(t, err, &valErr)
			assert.Equal(t, tc.wantField, valErr.Field)
		})
	}
}

func TestProvider_Authenticate(t *testing.T) {
	p := NewProvider(&Config{
		IDPMetadataURL: "https://idp.example.com/metadata",
		EmailAttribute: "mail",
		SkipVerify:     true,
	})
	assert.True(t, p.HasTLS())
	assert.True(t, p.UseTLS())
	assert.True(t, p.SkipTLSVerify())

	_, err := p.Authenticate(logx.NewNoopLogger(), "alice", "secret")
	require.Error(t, err)
	assert.True(t, auth.IsErrBadCredentials(err))
}

func TestProvider_ServiceProviderAndMetadataCache(t *testing.T) {
	beforeAllowlist := conf.Security.LocalNetworkAllowlist
	t.Cleanup(func() { conf.Security.LocalNetworkAllowlist = beforeAllowlist })
	conf.Security.LocalNetworkAllowlist = []string{"127.0.0.1"}

	var fetches atomic.Int32
	idpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		ed := crewjamsaml.EntityDescriptor{
			EntityID:   "https://idp.example.com/metadata",
			ValidUntil: time.Now().Add(time.Hour),
			IDPSSODescriptors: []crewjamsaml.IDPSSODescriptor{
				{
					SSODescriptor: crewjamsaml.SSODescriptor{
						RoleDescriptor: crewjamsaml.RoleDescriptor{
							ProtocolSupportEnumeration: "urn:oasis:names:tc:SAML:2.0:protocol",
						},
					},
					SingleSignOnServices: []crewjamsaml.Endpoint{
						{
							Binding:  crewjamsaml.HTTPRedirectBinding,
							Location: "https://idp.example.com/sso",
						},
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/samlmetadata+xml")
		require.NoError(t, xml.NewEncoder(w).Encode(ed))
	}))
	t.Cleanup(idpServer.Close)

	ecCert, ecKey := generateECDSAKeyPairPEM(t)
	p := NewProvider(&Config{
		IDPMetadataURL:             idpServer.URL,
		EmailAttribute:             "mail",
		ServiceProviderCertificate: ecCert,
		ServiceProviderPrivateKey:  ecKey,
	})
	current := time.Now()
	p.clock = func() time.Time { return current }

	metaURL, err := url.Parse("https://git.example.com/user/saml/1/metadata")
	require.NoError(t, err)
	acsURL, err := url.Parse("https://git.example.com/user/saml/1/acs")
	require.NoError(t, err)

	// Building SP without fetchIDP does not contact the IdP.
	spNoIDP, err := p.ServiceProvider(context.Background(), metaURL, acsURL, false)
	require.NoError(t, err)
	assert.Equal(t, int32(0), fetches.Load())
	assert.Equal(t, metaURL.String(), spNoIDP.EntityID)
	assert.Equal(t, dsig.ECDSASHA256SignatureMethod, spNoIDP.SignatureMethod)

	// First ServiceProvider with fetchIDP fetches and caches IdP metadata.
	sp, err := p.ServiceProvider(context.Background(), metaURL, acsURL, true)
	require.NoError(t, err)
	assert.Equal(t, int32(1), fetches.Load())
	require.NotNil(t, sp.IDPMetadata)
	assert.Equal(t, "https://idp.example.com/metadata", sp.IDPMetadata.EntityID)

	// Second call within TTL uses cache.
	_, err = p.ServiceProvider(context.Background(), metaURL, acsURL, true)
	require.NoError(t, err)
	assert.Equal(t, int32(1), fetches.Load())

	// Advancing past TTL refreshes metadata.
	current = current.Add(metadataCacheTTL + time.Second)
	_, err = p.ServiceProvider(context.Background(), metaURL, acsURL, true)
	require.NoError(t, err)
	assert.Equal(t, int32(2), fetches.Load())
}

func TestProvider_BlockedLocalHostname(t *testing.T) {
	beforeAllowlist := conf.Security.LocalNetworkAllowlist
	t.Cleanup(func() { conf.Security.LocalNetworkAllowlist = beforeAllowlist })
	conf.Security.LocalNetworkAllowlist = nil

	p := NewProvider(&Config{
		IDPMetadataURL: "http://127.0.0.1:9999/metadata",
		EmailAttribute: "mail",
	})
	metaURL, _ := url.Parse("https://git.example.com/user/saml/1/metadata")
	acsURL, _ := url.Parse("https://git.example.com/user/saml/1/acs")

	_, err := p.ServiceProvider(context.Background(), metaURL, acsURL, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "blocked by local network policy")
}

func TestRequestTracker_SameSitePolicyAndIsolation(t *testing.T) {
	beforeSecret := conf.Security.SecretKey
	t.Cleanup(func() { conf.Security.SecretKey = beforeSecret })
	conf.Security.SecretKey = "unit-test-secret-key"

	makeSP := func(scheme string) *crewjamsaml.ServiceProvider {
		metaURL, _ := url.Parse(scheme + "://git.example.com/user/saml/7/metadata")
		acsURL, _ := url.Parse(scheme + "://git.example.com/user/saml/7/acs")
		return &crewjamsaml.ServiceProvider{
			EntityID:    metaURL.String(),
			MetadataURL: *metaURL,
			AcsURL:      *acsURL,
		}
	}

	t.Run("HTTPS ACS issues SameSite=None and Secure cookie", func(t *testing.T) {
		sp := makeSP("https")
		tracker, err := RequestTracker(7, sp)
		require.NoError(t, err)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://git.example.com/user/saml/7?redirect_to=%2Forg%2Frepo%3Ftab%3Dissues", nil)
		index, err := TrackAuthenticationRequest(tracker, rec, req, "id-https-1", "/org/repo?tab=issues")
		require.NoError(t, err)
		assert.LessOrEqual(t, len(index), crewjamsaml.MaxRelayStateLength)

		cookies := rec.Result().Cookies()
		require.Len(t, cookies, 1)
		assert.Equal(t, http.SameSiteNoneMode, cookies[0].SameSite)
		assert.True(t, cookies[0].Secure)
		assert.Equal(t, "/user/saml/7/acs", cookies[0].Path)

		acsReq := httptest.NewRequest(http.MethodPost, "https://git.example.com/user/saml/7/acs", nil)
		acsReq.AddCookie(cookies[0])
		tracked, err := tracker.GetTrackedRequest(acsReq, index)
		require.NoError(t, err)
		assert.Equal(t, "id-https-1", tracked.SAMLRequestID)
		assert.Equal(t, "/org/repo?tab=issues", tracked.URI)

		// Another source ID cannot decode this source's tracked request.
		otherTracker, err := RequestTracker(8, sp)
		require.NoError(t, err)
		_, err = otherTracker.GetTrackedRequest(acsReq, index)
		require.Error(t, err)
	})

	t.Run("HTTP ACS issues SameSite=Lax cookie", func(t *testing.T) {
		sp := makeSP("http")
		tracker, err := RequestTracker(7, sp)
		require.NoError(t, err)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://git.example.com/user/saml/7", nil)
		_, err = TrackAuthenticationRequest(tracker, rec, req, "id-http-1", "/")
		require.NoError(t, err)

		cookies := rec.Result().Cookies()
		require.Len(t, cookies, 1)
		assert.Equal(t, http.SameSiteLaxMode, cookies[0].SameSite)
		assert.False(t, cookies[0].Secure)
	})
}

func TestProvider_ExternalAccount(t *testing.T) {
	p := NewProvider(&Config{
		IDPMetadataURL:    "https://idp.example.com/metadata",
		LoginAttribute:    "uid",
		UsernameAttribute: "preferred_username",
		EmailAttribute:    "mail",
		FullNameAttribute: "displayName",
		AdminAttribute:    "groups",
		AdminValue:        "gogs-admins",
	})

	assertion := &crewjamsaml.Assertion{
		Subject: &crewjamsaml.Subject{
			NameID: &crewjamsaml.NameID{Value: "subject-fallback@example.com"},
		},
		AttributeStatements: []crewjamsaml.AttributeStatement{
			{
				Attributes: []crewjamsaml.Attribute{
					{Name: "uid", Values: []crewjamsaml.AttributeValue{{Value: "emp-42"}}},
					{FriendlyName: "preferred_username", Values: []crewjamsaml.AttributeValue{{Value: "ada"}}},
					{Name: "mail", Values: []crewjamsaml.AttributeValue{{Value: "ada@example.com"}}},
					{Name: "displayName", Values: []crewjamsaml.AttributeValue{{Value: "Ada Lovelace"}}},
					{Name: "groups", Values: []crewjamsaml.AttributeValue{{Value: "developers"}, {Value: "gogs-admins"}}},
				},
			},
		},
	}

	acct, err := p.ExternalAccount(assertion)
	require.NoError(t, err)
	assert.Equal(t, &auth.ExternalAccount{
		Login:     "emp-42",
		Name:      "ada",
		FullName:  "Ada Lovelace",
		Email:     "ada@example.com",
		Admin:     true,
		SyncAdmin: true,
	}, acct)

	t.Run("falls back to Subject NameID for login, email, and username prefix", func(t *testing.T) {
		minimal := NewProvider(&Config{
			IDPMetadataURL: "https://idp.example.com/metadata",
			EmailAttribute: "mail",
		})
		acct, err := minimal.ExternalAccount(&crewjamsaml.Assertion{
			Subject: &crewjamsaml.Subject{
				NameID: &crewjamsaml.NameID{Value: "grace.hopper@example.com"},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "grace.hopper@example.com", acct.Login)
		assert.Equal(t, "grace.hopper", acct.Name)
		assert.Equal(t, "grace.hopper@example.com", acct.Email)
		assert.False(t, acct.Admin)
		assert.False(t, acct.SyncAdmin)
	})

	t.Run("rejects missing email", func(t *testing.T) {
		_, err := p.ExternalAccount(&crewjamsaml.Assertion{
			Subject: &crewjamsaml.Subject{
				NameID: &crewjamsaml.NameID{Value: "opaque-subject-id"},
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing required email attribute")
	})
}
