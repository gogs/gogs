package integrationtests

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"
	crewjamsaml "github.com/crewjam/saml"
	"github.com/pquerna/otp/totp"
	dsig "github.com/russellhaering/goxmldsig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gogs.io/gogs/internal/auth"
	"gogs.io/gogs/internal/auth/saml"
	"gogs.io/gogs/internal/database"
)

type testSAMLIdP struct {
	server      *httptest.Server
	entityID    string
	metadataURL string
	ssoURL      string
	key         *rsa.PrivateKey
	cert        *x509.Certificate
}

func newTestSAMLIdP(t *testing.T, bindings []string) *testSAMLIdP {
	t.Helper()

	key, cert, _, _ := generateIntegrationRSAKeyPair(t, "Test SAML IdP")
	certB64 := base64.StdEncoding.EncodeToString(cert.Raw)

	idp := &testSAMLIdP{
		key:  key,
		cert: cert,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/metadata", func(w http.ResponseWriter, _ *http.Request) {
		ssoServices := make([]crewjamsaml.Endpoint, 0, len(bindings))
		for _, binding := range bindings {
			ssoServices = append(ssoServices, crewjamsaml.Endpoint{
				Binding:  binding,
				Location: idp.ssoURL,
			})
		}
		descriptor := crewjamsaml.EntityDescriptor{
			EntityID: idp.entityID,
			IDPSSODescriptors: []crewjamsaml.IDPSSODescriptor{
				{
					SSODescriptor: crewjamsaml.SSODescriptor{
						RoleDescriptor: crewjamsaml.RoleDescriptor{
							ProtocolSupportEnumeration: "urn:oasis:names:tc:SAML:2.0:protocol",
							KeyDescriptors: []crewjamsaml.KeyDescriptor{
								{
									Use: "signing",
									KeyInfo: crewjamsaml.KeyInfo{
										X509Data: crewjamsaml.X509Data{
											X509Certificates: []crewjamsaml.X509Certificate{
												{Data: certB64},
											},
										},
									},
								},
							},
						},
					},
					SingleSignOnServices: ssoServices,
				},
			},
		}
		payload, err := xml.Marshal(descriptor)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/samlmetadata+xml")
		_, _ = w.Write(payload)
	})

	idp.server = httptest.NewServer(mux)
	t.Cleanup(idp.server.Close)
	idp.entityID = idp.server.URL + "/metadata"
	idp.metadataURL = idp.server.URL + "/metadata"
	idp.ssoURL = idp.server.URL + "/sso"
	return idp
}

func (idp *testSAMLIdP) buildSignedResponse(
	t *testing.T,
	acsURL string,
	spEntityID string,
	inResponseTo string,
	nameID string,
	attrs map[string][]string,
) string {
	t.Helper()

	now := time.Now().UTC()
	respID := fmt.Sprintf("id-%d", now.UnixNano())
	assertionID := fmt.Sprintf("assertion-%d", now.UnixNano())

	var attrList []crewjamsaml.Attribute
	for k, vals := range attrs {
		values := make([]crewjamsaml.AttributeValue, 0, len(vals))
		for _, v := range vals {
			values = append(values, crewjamsaml.AttributeValue{
				Type:  "xs:string",
				Value: v,
			})
		}
		attrList = append(attrList, crewjamsaml.Attribute{
			Name:       k,
			NameFormat: "urn:oasis:names:tc:SAML:2.0:attrname-format:basic",
			Values:     values,
		})
	}

	samlResp := crewjamsaml.Response{
		ID:           respID,
		InResponseTo: inResponseTo,
		Version:      "2.0",
		IssueInstant: now,
		Destination:  acsURL,
		Issuer: &crewjamsaml.Issuer{
			Format: "urn:oasis:names:tc:SAML:2.0:nameid-format:entity",
			Value:  idp.entityID,
		},
		Status: crewjamsaml.Status{
			StatusCode: crewjamsaml.StatusCode{
				Value: crewjamsaml.StatusSuccess,
			},
		},
		Assertion: &crewjamsaml.Assertion{
			ID:           assertionID,
			IssueInstant: now,
			Version:      "2.0",
			Issuer: crewjamsaml.Issuer{
				Format: "urn:oasis:names:tc:SAML:2.0:nameid-format:entity",
				Value:  idp.entityID,
			},
			Subject: &crewjamsaml.Subject{
				NameID: &crewjamsaml.NameID{
					Format: "urn:oasis:names:tc:SAML:2.0:nameid-format:persistent",
					Value:  nameID,
				},
				SubjectConfirmations: []crewjamsaml.SubjectConfirmation{
					{
						Method: "urn:oasis:names:tc:SAML:2.0:cm:bearer",
						SubjectConfirmationData: &crewjamsaml.SubjectConfirmationData{
							InResponseTo: inResponseTo,
							NotOnOrAfter: now.Add(5 * time.Minute),
							Recipient:    acsURL,
						},
					},
				},
			},
			Conditions: &crewjamsaml.Conditions{
				NotBefore:    now.Add(-time.Minute),
				NotOnOrAfter: now.Add(5 * time.Minute),
				AudienceRestrictions: []crewjamsaml.AudienceRestriction{
					{
						Audience: crewjamsaml.Audience{Value: spEntityID},
					},
				},
			},
			AuthnStatements: []crewjamsaml.AuthnStatement{
				{
					AuthnInstant: now,
					SessionIndex: respID,
					AuthnContext: crewjamsaml.AuthnContext{
						AuthnContextClassRef: &crewjamsaml.AuthnContextClassRef{
							Value: "urn:oasis:names:tc:SAML:2.0:ac:classes:PasswordProtectedTransport",
						},
					},
				},
			},
			AttributeStatements: []crewjamsaml.AttributeStatement{
				{Attributes: attrList},
			},
		},
	}

	assertionEl := samlResp.Assertion.Element()
	signingCtx := dsig.NewDefaultSigningContext(dsig.TLSCertKeyStore{
		PrivateKey:  idp.key,
		Certificate: [][]byte{idp.cert.Raw},
	})
	signingCtx.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
	require.NoError(t, signingCtx.SetSignatureMethod(dsig.RSASHA256SignatureMethod))

	signedAssertionEl, err := signingCtx.SignEnveloped(assertionEl)
	require.NoError(t, err)

	sigEl := signedAssertionEl.FindElement("./Signature")
	require.NotNil(t, sigEl)
	samlResp.Assertion.Signature = sigEl

	respEl := samlResp.Element()
	signedRespEl, err := signingCtx.SignEnveloped(respEl)
	require.NoError(t, err)

	doc := etree.NewDocument()
	doc.SetRoot(signedRespEl)
	rawXML, err := doc.WriteToBytes()
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(rawXML)
}

func generateIntegrationRSAKeyPair(t *testing.T, cn string) (*rsa.PrivateKey, *x509.Certificate, string, string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	cert, certPEM, keyPEM := issueIntegrationCert(t, key, &key.PublicKey, cn)
	return key, cert, certPEM, keyPEM
}

func issueIntegrationCert(t *testing.T, priv crypto.Signer, pub any, cn string) (*x509.Certificate, string, string) {
	t.Helper()

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	return cert, string(certPEM), string(keyPEM)
}

func decodeRedirectAuthnRequest(t *testing.T, location string) (authnReq crewjamsaml.AuthnRequest, relayState string, query url.Values) {
	t.Helper()

	parsed, err := url.Parse(location)
	require.NoError(t, err)
	query = parsed.Query()
	relayState = query.Get("RelayState")
	require.NotEmpty(t, relayState)

	rawDeflated, err := base64.StdEncoding.DecodeString(query.Get("SAMLRequest"))
	require.NoError(t, err)
	inflated, err := io.ReadAll(flate.NewReader(bytes.NewReader(rawDeflated)))
	require.NoError(t, err)
	require.NoError(t, xml.Unmarshal(inflated, &authnReq))
	require.NotEmpty(t, authnReq.ID)
	return authnReq, relayState, query
}

func newSeededSAMLSource(t *testing.T, cfg saml.Config) *database.LoginSource {
	t.Helper()

	source, err := database.Handle.LoginSources().Create(t.Context(), database.CreateLoginSourceOptions{
		Type:      auth.SAML,
		Name:      UniqueName("saml-"),
		Activated: true,
		Config:    &cfg,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx := context.Background()
		var userIDs []int64
		if err := gormDB.Model(new(database.User)).Where("login_source = ?", source.ID).Pluck("id", &userIDs).Error; err == nil {
			for _, id := range userIDs {
				_ = database.Handle.Users().DeleteByID(ctx, id, true)
			}
		}
		_ = database.Handle.LoginSources().DeleteByID(ctx, source.ID)
	})
	return source
}

func postCrossSiteSAMLACS(c *client, sourceID int64, samlResponseB64, relayState string) (int, http.Header, []byte) {
	c.t.Helper()

	form := url.Values{
		"SAMLResponse": {samlResponseB64},
		"RelayState":   {relayState},
	}
	req, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodPost,
		fmt.Sprintf("%s/user/saml/%d/acs", c.baseURL, sourceID),
		strings.NewReader(form.Encode()),
	)
	require.NoError(c.t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Simulate a modern browser cross-site form POST from the external IdP.
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://idp.example.com")

	resp, err := c.http.Do(req)
	require.NoError(c.t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(c.t, err)
	return resp.StatusCode, resp.Header, body
}

func TestAdminSAMLAuthSources(t *testing.T) {
	t.Parallel()

	admin, nonAdmin, anonymous := adminClients(t)
	_, _, spCertPEM, spKeyPEM := generateIntegrationRSAKeyPair(t, "Gogs SP")
	_, _, otherCertPEM, _ := generateIntegrationRSAKeyPair(t, "Mismatched SP")

	name := UniqueName("saml-admin-")
	body := map[string]any{
		"type":                       auth.SAML,
		"name":                       name,
		"isActive":                   true,
		"isDefault":                  false,
		"idpMetadataURL":             "https://idp.example.com/saml/metadata",
		"serviceProviderIssuer":      "https://gogs.example.com/saml",
		"serviceProviderCertificate": spCertPEM,
		"serviceProviderPrivateKey":  spKeyPEM,
		"loginAttribute":             "uid",
		"usernameAttribute":          "username",
		"emailAttribute":             "email",
		"fullNameAttribute":          "displayName",
		"adminAttribute":             "groups",
		"adminValue":                 "gogs-admins",
		"skipVerify":                 true,
	}

	adminAssertTurnedAway(t, nonAdmin, anonymous, http.MethodPost, "/api/web/admin/auths", body)

	t.Run("validation errors", func(t *testing.T) {
		missingURL := map[string]any{
			"type":           auth.SAML,
			"name":           UniqueName("saml-invalid-"),
			"emailAttribute": "email",
		}
		status, respBody := admin.do(http.MethodPost, "/api/web/admin/auths", missingURL)
		assert.Equal(t, http.StatusBadRequest, status, "response: %s", respBody)
		assert.Contains(t, adminFieldErrors(t, respBody), "idpMetadataURL")

		missingEmail := map[string]any{
			"type":           auth.SAML,
			"name":           UniqueName("saml-invalid-"),
			"idpMetadataURL": "https://idp.example.com/metadata",
		}
		status, respBody = admin.do(http.MethodPost, "/api/web/admin/auths", missingEmail)
		assert.Equal(t, http.StatusBadRequest, status, "response: %s", respBody)
		assert.Contains(t, adminFieldErrors(t, respBody), "emailAttribute")

		mismatchedKeyPair := map[string]any{
			"type":                       auth.SAML,
			"name":                       UniqueName("saml-invalid-"),
			"idpMetadataURL":             "https://idp.example.com/metadata",
			"emailAttribute":             "email",
			"serviceProviderCertificate": otherCertPEM,
			"serviceProviderPrivateKey":  spKeyPEM,
		}
		status, respBody = admin.do(http.MethodPost, "/api/web/admin/auths", mismatchedKeyPair)
		assert.Equal(t, http.StatusBadRequest, status, "response: %s", respBody)
		assert.Contains(t, adminFieldErrors(t, respBody), "serviceProviderPrivateKey")

		halfAdmin := map[string]any{
			"type":           auth.SAML,
			"name":           UniqueName("saml-invalid-"),
			"idpMetadataURL": "https://idp.example.com/metadata",
			"emailAttribute": "email",
			"adminAttribute": "groups",
		}
		status, respBody = admin.do(http.MethodPost, "/api/web/admin/auths", halfAdmin)
		assert.Equal(t, http.StatusBadRequest, status, "response: %s", respBody)
		assert.Contains(t, adminFieldErrors(t, respBody), "adminValue")
	})

	var created struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	admin.doJSON(http.MethodPost, "/api/web/admin/auths", body, http.StatusCreated, &created)
	t.Cleanup(func() { _ = database.Handle.LoginSources().DeleteByID(context.Background(), created.ID) })
	path := "/api/web/admin/auths/" + strconv.FormatInt(created.ID, 10)

	// Private key is never returned by GET; hasServiceProviderPrivateKey and SP URLs are exposed.
	status, respBody := admin.do(http.MethodGet, path, nil)
	require.Equal(t, http.StatusOK, status, "response: %s", respBody)
	assert.NotContains(t, string(respBody), "PRIVATE KEY")
	assert.Contains(t, string(respBody), `"hasServiceProviderPrivateKey":true`)
	assert.Contains(t, string(respBody), fmt.Sprintf(`"samlMetadataURL":"%s/user/saml/%d/metadata"`, serverURL, created.ID))
	assert.Contains(t, string(respBody), fmt.Sprintf(`"samlACSURL":"%s/user/saml/%d/acs"`, serverURL, created.ID))

	// Sign-in API lists active SAML sources in samlLoginSources and omits them from password loginSources.
	var signInResp struct {
		LoginSources     []struct{ ID int64 } `json:"loginSources"`
		SAMLLoginSources []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"samlLoginSources"`
	}
	anonymous.doJSON(http.MethodGet, "/api/web/user/sign-in", nil, http.StatusOK, &signInResp)
	for _, s := range signInResp.LoginSources {
		assert.NotEqual(t, created.ID, s.ID, "SAML source leaked into password loginSources")
	}
	foundSAML := false
	for _, s := range signInResp.SAMLLoginSources {
		if s.ID == created.ID && s.Name == name {
			foundSAML = true
		}
	}
	assert.True(t, foundSAML, "SAML source missing from samlLoginSources")

	// Updating without resending serviceProviderPrivateKey preserves the stored private key.
	delete(body, "serviceProviderPrivateKey")
	body["emailAttribute"] = "mail"
	status, respBody = admin.do(http.MethodPatch, path, body)
	require.Equal(t, http.StatusNoContent, status, "response: %s", respBody)

	stored, err := database.Handle.LoginSources().GetByID(t.Context(), created.ID)
	require.NoError(t, err)
	assert.Equal(t, "mail", stored.SAML().EmailAttribute)
	assert.Equal(t, strings.TrimSpace(spKeyPEM), stored.SAML().ServiceProviderPrivateKey)

	// Replacing certificate with one that does not match the preserved private key fails validation.
	body["serviceProviderCertificate"] = otherCertPEM
	status, respBody = admin.do(http.MethodPatch, path, body)
	assert.Equal(t, http.StatusBadRequest, status, "response: %s", respBody)
	assert.Contains(t, adminFieldErrors(t, respBody), "serviceProviderPrivateKey")

	// Clearing certificate clears the preserved private key cleanly (unsigned AuthnRequests).
	body["serviceProviderCertificate"] = ""
	status, respBody = admin.do(http.MethodPatch, path, body)
	require.Equal(t, http.StatusNoContent, status, "response: %s", respBody)
	stored, err = database.Handle.LoginSources().GetByID(t.Context(), created.ID)
	require.NoError(t, err)
	assert.Empty(t, stored.SAML().ServiceProviderCertificate)
	assert.Empty(t, stored.SAML().ServiceProviderPrivateKey)
}

func TestSAMLSingleSignOn(t *testing.T) {
	t.Parallel()

	idp := newTestSAMLIdP(t, []string{crewjamsaml.HTTPRedirectBinding})
	_, _, spCertPEM, spKeyPEM := generateIntegrationRSAKeyPair(t, "Gogs SP Signed")

	source := newSeededSAMLSource(t, saml.Config{
		IDPMetadataURL:             idp.metadataURL,
		ServiceProviderCertificate: spCertPEM,
		ServiceProviderPrivateKey:  spKeyPEM,
		UsernameAttribute:          "username",
		EmailAttribute:             "email",
		FullNameAttribute:          "displayName",
		AdminAttribute:             "groups",
		AdminValue:                 "gogs-admins",
	})

	spEntityID := fmt.Sprintf("%s/user/saml/%d/metadata", serverURL, source.ID)
	acsURL := fmt.Sprintf("%s/user/saml/%d/acs", serverURL, source.ID)

	t.Run("SP metadata endpoint", func(t *testing.T) {
		c := newClient(t)
		status, headers, body := c.doRaw(http.MethodGet, fmt.Sprintf("/user/saml/%d/metadata", source.ID), "", nil)
		require.Equal(t, http.StatusOK, status, "response: %s", body)
		assert.Contains(t, headers.Get("Content-Type"), "application/samlmetadata+xml")

		var ed crewjamsaml.EntityDescriptor
		require.NoError(t, xml.Unmarshal(body, &ed))
		assert.Equal(t, spEntityID, ed.EntityID)
		require.Len(t, ed.SPSSODescriptors, 1)
		require.NotEmpty(t, ed.SPSSODescriptors[0].AssertionConsumerServices)
		assert.Equal(t, acsURL, ed.SPSSODescriptors[0].AssertionConsumerServices[0].Location)
		assert.NotEmpty(t, ed.SPSSODescriptors[0].KeyDescriptors)

		status, _ = c.do(http.MethodGet, "/user/saml/999999999/metadata", nil)
		assert.Equal(t, http.StatusNotFound, status)
	})

	t.Run("signed Redirect AuthnRequest and cross-site ACS first-login provisioning", func(t *testing.T) {
		c := newClient(t)
		startPath := fmt.Sprintf("/user/saml/%d?redirect_to=%s", source.ID, url.QueryEscape("/explore/repos"))
		status, headers, body := c.doRaw(http.MethodGet, startPath, "", nil)
		require.Equal(t, http.StatusFound, status, "response: %s", body)

		location := headers.Get("Location")
		require.True(t, strings.HasPrefix(location, idp.ssoURL+"?"), "unexpected redirect %q", location)
		authnReq, relayState, query := decodeRedirectAuthnRequest(t, location)
		assert.Equal(t, spEntityID, authnReq.Issuer.Value)
		assert.Equal(t, acsURL, authnReq.AssertionConsumerServiceURL)
		assert.Equal(t, dsig.RSASHA256SignatureMethod, query.Get("SigAlg"))
		assert.NotEmpty(t, query.Get("Signature"))

		username := UniqueName("samluser-")
		email := username + "@example.org"
		extID := "urn:uuid:" + UniqueName("subject-")
		samlResp := idp.buildSignedResponse(t, acsURL, spEntityID, authnReq.ID, extID, map[string][]string{
			"username":    {username},
			"email":       {email},
			"displayName": {"Ada Lovelace"},
			"groups":      {"engineering"},
		})

		status, acsHeaders, acsBody := postCrossSiteSAMLACS(c, source.ID, samlResp, relayState)
		require.Equal(t, http.StatusSeeOther, status, "response: %s", acsBody)
		assert.Equal(t, "/explore/repos", acsHeaders.Get("Location"))
		assert.Equal(t, username, c.username())

		createdUser, err := database.Handle.Users().GetByUsername(t.Context(), username)
		require.NoError(t, err)
		assert.Equal(t, source.ID, createdUser.LoginSource)
		assert.Equal(t, extID, createdUser.LoginName)
		assert.Equal(t, email, createdUser.Email)
		assert.Equal(t, "Ada Lovelace", createdUser.FullName)
		assert.True(t, createdUser.IsActive)
		assert.False(t, createdUser.IsAdmin)

		// Replay of the exact same RelayState / assertion is rejected.
		status, replayHeaders, _ := postCrossSiteSAMLACS(c, source.ID, samlResp, relayState)
		require.Equal(t, http.StatusSeeOther, status)
		assert.Contains(t, replayHeaders.Get("Location"), "/user/sign-in?saml_error=failed")

		// Subsequent login updates profile attributes and promotes user to admin when group matches.
		c2 := newClient(t)
		status, headers, _ = c2.doRaw(http.MethodGet, fmt.Sprintf("/user/saml/%d", source.ID), "", nil)
		require.Equal(t, http.StatusFound, status)
		authnReq2, relayState2, _ := decodeRedirectAuthnRequest(t, headers.Get("Location"))
		samlResp2 := idp.buildSignedResponse(t, acsURL, spEntityID, authnReq2.ID, extID, map[string][]string{
			"username":    {username},
			"email":       {"updated-" + email},
			"displayName": {"Countess Ada"},
			"groups":      {"engineering", "gogs-admins"},
		})
		status, acsHeaders2, _ := postCrossSiteSAMLACS(c2, source.ID, samlResp2, relayState2)
		require.Equal(t, http.StatusSeeOther, status)
		assert.Equal(t, "/", acsHeaders2.Get("Location"))
		assert.Equal(t, username, c2.username())

		updatedUser, err := database.Handle.Users().GetByID(t.Context(), createdUser.ID)
		require.NoError(t, err)
		assert.Equal(t, "updated-"+email, updatedUser.Email)
		assert.Equal(t, "Countess Ada", updatedUser.FullName)
		assert.True(t, updatedUser.IsAdmin)
	})

	t.Run("two-factor authentication handoff", func(t *testing.T) {
		username := UniqueName("saml2fa-")
		email := username + "@example.org"
		extID := "urn:uuid:" + UniqueName("mfa-")

		// Provision user via first SAML login, then enable TOTP 2FA on the account.
		initClient := newClient(t)
		status, headers, _ := initClient.doRaw(http.MethodGet, fmt.Sprintf("/user/saml/%d", source.ID), "", nil)
		require.Equal(t, http.StatusFound, status)
		authnReq, relayState, _ := decodeRedirectAuthnRequest(t, headers.Get("Location"))
		samlResp := idp.buildSignedResponse(t, acsURL, spEntityID, authnReq.ID, extID, map[string][]string{
			"username": {username},
			"email":    {email},
		})
		status, _, _ = postCrossSiteSAMLACS(initClient, source.ID, samlResp, relayState)
		require.Equal(t, http.StatusSeeOther, status)

		u, err := database.Handle.Users().GetByUsername(t.Context(), username)
		require.NoError(t, err)
		tf, err := EnableTwoFactor(t.Context(), u.ID)
		require.NoError(t, err)

		// Sign in again via SAML: ACS must NOT complete sign-in yet, and must redirect to /user/mfa.
		mfaClient := newClient(t)
		status, headers, _ = mfaClient.doRaw(http.MethodGet, fmt.Sprintf("/user/saml/%d?redirect_to=%s", source.ID, url.QueryEscape("/explore/users")), "", nil)
		require.Equal(t, http.StatusFound, status)
		authnReq2, relayState2, _ := decodeRedirectAuthnRequest(t, headers.Get("Location"))
		samlResp2 := idp.buildSignedResponse(t, acsURL, spEntityID, authnReq2.ID, extID, map[string][]string{
			"username": {username},
			"email":    {email},
		})
		status, mfaHeaders, _ := postCrossSiteSAMLACS(mfaClient, source.ID, samlResp2, relayState2)
		require.Equal(t, http.StatusSeeOther, status)
		assert.Equal(t, "/user/mfa?redirect_to=%2Fexplore%2Fusers", mfaHeaders.Get("Location"))
		assert.Empty(t, mfaClient.username(), "user must not be signed in before MFA verification")
		assert.Equal(t, u.ID, mfaClient.sessionValue("mfaUserID"))

		passcode, err := totp.GenerateCode(tf.Secret, time.Now())
		require.NoError(t, err)
		status, body := mfaClient.do(http.MethodPost, "/api/web/user/mfa", map[string]any{"passcode": passcode})
		require.Equal(t, http.StatusOK, status, "response: %s", body)
		assert.Equal(t, username, mfaClient.username())
	})

	t.Run("local account collision and unsolicited response rejection", func(t *testing.T) {
		localUser := seedUser(t, CreateUserOptions{})

		c := newClient(t)
		status, headers, _ := c.doRaw(http.MethodGet, fmt.Sprintf("/user/saml/%d", source.ID), "", nil)
		require.Equal(t, http.StatusFound, status)
		authnReq, relayState, _ := decodeRedirectAuthnRequest(t, headers.Get("Location"))

		// Assertion claims the existing local user's username: must not hijack local account!
		collidingResp := idp.buildSignedResponse(t, acsURL, spEntityID, authnReq.ID, "attacker-id", map[string][]string{
			"username": {localUser.Name},
			"email":    {"attacker-" + localUser.Email},
		})
		status, acsHeaders, _ := postCrossSiteSAMLACS(c, source.ID, collidingResp, relayState)
		require.Equal(t, http.StatusSeeOther, status)
		assert.Contains(t, acsHeaders.Get("Location"), "saml_error=conflict")
		assert.Empty(t, c.username())

		// Unsolicited IdP-initiated POST without RelayState/tracked request is rejected.
		unsolicitedClient := newClient(t)
		unsolicitedResp := idp.buildSignedResponse(t, acsURL, spEntityID, "", "unsolicited-id", map[string][]string{
			"username": {UniqueName("unsolicited-")},
			"email":    {UniqueName("unsolicited-") + "@example.org"},
		})
		status, acsHeaders, _ = postCrossSiteSAMLACS(unsolicitedClient, source.ID, unsolicitedResp, "")
		require.Equal(t, http.StatusSeeOther, status)
		assert.Contains(t, acsHeaders.Get("Location"), "saml_error=failed")
		assert.Empty(t, unsolicitedClient.username())
	})

	t.Run("HTTP-POST AuthnRequest fallback binding and reverse-proxy ACS", func(t *testing.T) {
		postOnlyIDP := newTestSAMLIdP(t, []string{crewjamsaml.HTTPPostBinding})
		postSource := newSeededSAMLSource(t, saml.Config{
			IDPMetadataURL:    postOnlyIDP.metadataURL,
			UsernameAttribute: "username",
			EmailAttribute:    "email",
		})

		c := newClient(t)
		c.baseURL = proxiedServerURL
		status, headers, body := c.doRaw(http.MethodGet, fmt.Sprintf("/user/saml/%d", postSource.ID), "", nil)
		require.Equal(t, http.StatusOK, status, "response: %s", body)
		assert.Contains(t, headers.Get("Content-Type"), "text/html")

		samlReqMatch := regexp.MustCompile(`name="SAMLRequest" value="([^"]+)"`).FindSubmatch(body)
		relayMatch := regexp.MustCompile(`name="RelayState" value="([^"]+)"`).FindSubmatch(body)
		require.Len(t, samlReqMatch, 2)
		require.Len(t, relayMatch, 2)

		rawSAMLRequest := html.UnescapeString(string(samlReqMatch[1]))
		rawRelayState := html.UnescapeString(string(relayMatch[1]))
		authnXML, err := base64.StdEncoding.DecodeString(rawSAMLRequest)
		require.NoError(t, err)
		var authnReq crewjamsaml.AuthnRequest
		require.NoError(t, xml.Unmarshal(authnXML, &authnReq))

		proxiedEntityID := fmt.Sprintf("%s/user/saml/%d/metadata", proxiedServerURL, postSource.ID)
		proxiedACS := fmt.Sprintf("%s/user/saml/%d/acs", proxiedServerURL, postSource.ID)
		assert.Equal(t, proxiedEntityID, authnReq.Issuer.Value)
		assert.Equal(t, proxiedACS, authnReq.AssertionConsumerServiceURL)

		username := UniqueName("samlproxy-")
		samlResp := postOnlyIDP.buildSignedResponse(t, proxiedACS, proxiedEntityID, authnReq.ID, username, map[string][]string{
			"username": {username},
			"email":    {username + "@example.org"},
		})
		status, acsHeaders, acsBody := postCrossSiteSAMLACS(c, postSource.ID, samlResp, rawRelayState)
		require.Equal(t, http.StatusSeeOther, status, "response: %s", acsBody)
		assert.Equal(t, "/", acsHeaders.Get("Location"))
		assert.Equal(t, username, c.username())
	})
}
