package saml

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	crewjamsaml "github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/auth"
	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/netx"
)

const (
	metadataFetchTimeout   = 10 * time.Second
	metadataCacheTTL       = 10 * time.Minute
	maxMetadataBytes       = 2 << 20 // 2 MiB
	trackedRequestLifetime = 5 * time.Minute
	replayCacheMaxEntries  = 16384
)

var (
	// ErrDirectSignInNotSupported is returned when Authenticate is invoked on a
	// SAML provider via password-based login flows (e.g., Basic Auth or password form).
	ErrDirectSignInNotSupported = errors.New("SAML authentication requires browser redirect sign-in")

	sharedReplayCache = samlsp.NewMemoryReplayCache(replayCacheMaxEntries)
)

// Provider contains configuration and runtime metadata cache for a SAML 2.0
// Service Provider authentication source.
type Provider struct {
	config *Config

	mu          sync.RWMutex
	idpMetadata *crewjamsaml.EntityDescriptor
	fetchedAt   time.Time

	clock func() time.Time
}

// NewProvider creates a new SAML 2.0 authentication provider.
func NewProvider(cfg *Config) *Provider {
	if cfg == nil {
		cfg = &Config{}
	}
	return &Provider{
		config: cfg,
		clock:  time.Now,
	}
}

func (p *Provider) now() time.Time {
	if p.clock != nil {
		return p.clock()
	}
	return time.Now()
}

// Authenticate rejects direct username/password sign-in attempts because SAML
// authentication must proceed through the browser redirect/ACS exchange.
func (*Provider) Authenticate(_ *logx.Logger, login, _ string) (*auth.ExternalAccount, error) {
	return nil, errors.Wrap(
		auth.ErrBadCredentials{Args: map[string]any{"login": login}},
		ErrDirectSignInNotSupported.Error(),
	)
}

func (p *Provider) Config() any {
	return p.config
}

func (*Provider) HasTLS() bool {
	return true
}

func (p *Provider) UseTLS() bool {
	u, err := p.config.metadataURL()
	return err == nil && u.Scheme == "https"
}

func (p *Provider) SkipTLSVerify() bool {
	return p.config.SkipVerify
}

func (p *Provider) httpClient() *http.Client {
	return &http.Client{
		Timeout: metadataFetchTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: p.config.SkipVerify,
			},
		},
	}
}

func (p *Provider) cachedMetadata() *crewjamsaml.EntityDescriptor {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if p.idpMetadata == nil {
		return nil
	}
	now := p.now()
	if now.Sub(p.fetchedAt) >= metadataCacheTTL {
		return nil
	}
	if !p.idpMetadata.ValidUntil.IsZero() && !now.Before(p.idpMetadata.ValidUntil) {
		return nil
	}
	return p.idpMetadata
}

func (p *Provider) idpDescriptor(ctx context.Context) (*crewjamsaml.EntityDescriptor, error) {
	if cached := p.cachedMetadata(); cached != nil {
		return cached, nil
	}

	metadataURL, err := p.config.metadataURL()
	if err != nil {
		return nil, err
	}
	if netx.IsBlockedLocalHostname(metadataURL.Hostname(), conf.Security.LocalNetworkAllowlist) {
		return nil, errors.Errorf("IdP metadata host %q is blocked by local network policy", metadataURL.Hostname())
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataURL.String(), nil)
	if err != nil {
		return nil, errors.Wrap(err, "build IdP metadata request")
	}
	req.Header.Set("Accept", "application/samlmetadata+xml, application/xml, text/xml")

	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, errors.Wrap(err, "fetch IdP metadata")
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, errors.Errorf("fetch IdP metadata returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil {
		return nil, errors.Wrap(err, "read IdP metadata")
	}
	if len(body) > maxMetadataBytes {
		return nil, errors.Errorf("IdP metadata exceeds %d bytes", maxMetadataBytes)
	}

	descriptor, err := samlsp.ParseMetadata(body)
	if err != nil {
		return nil, errors.Wrap(err, "parse IdP metadata")
	}

	p.mu.Lock()
	p.idpMetadata = descriptor
	p.fetchedAt = p.now()
	p.mu.Unlock()
	return descriptor, nil
}

// ServiceProvider builds a configured SAML 2.0 ServiceProvider for this source.
// When fetchIDP is false (e.g., when serving SP metadata XML), IdP metadata is
// omitted so SP metadata stays available before the IdP is reachable.
func (p *Provider) ServiceProvider(ctx context.Context, metadataURL, acsURL *url.URL, fetchIDP bool) (*crewjamsaml.ServiceProvider, error) {
	if err := p.config.Validate(); err != nil {
		return nil, err
	}
	if metadataURL == nil || acsURL == nil {
		return nil, errors.New("service provider metadata URL and ACS URL are required")
	}

	signer, cert, sigMethod, err := p.config.signingCredentials()
	if err != nil {
		return nil, err
	}

	entityID := strings.TrimSpace(p.config.ServiceProviderIssuer)
	if entityID == "" {
		entityID = metadataURL.String()
	}

	sp := &crewjamsaml.ServiceProvider{
		EntityID:                         entityID,
		Key:                              signer,
		Certificate:                      cert,
		SignatureMethod:                  sigMethod,
		MetadataURL:                      *metadataURL,
		AcsURL:                           *acsURL,
		AssertionConsumerServiceBindings: []string{crewjamsaml.HTTPPostBinding},
		HTTPClient:                       p.httpClient(),
		ReplayCache:                      sharedReplayCache,
	}
	if fetchIDP {
		idpMetadata, err := p.idpDescriptor(ctx)
		if err != nil {
			return nil, err
		}
		sp.IDPMetadata = idpMetadata
	}
	return sp, nil
}

// deriveTrackerSigningKey derives a deterministic P-256 ECDSA key from
// Gogs' secret key and the login source ID to sign short-lived request-tracking
// cookies without touching the SP signing key.
func deriveTrackerSigningKey(secret string, sourceID int64) (*ecdsa.PrivateKey, error) {
	curve := elliptic.P256()
	n := curve.Params().N
	one := big.NewInt(1)
	info := fmt.Sprintf("gogs-saml-request-tracker:%d", sourceID)

	for counter := range 16 {
		material, err := hkdf.Key(sha256.New, []byte(secret), []byte{byte(counter)}, info, 32)
		if err != nil {
			return nil, errors.Wrap(err, "derive request tracker key")
		}
		d := new(big.Int).SetBytes(material)
		if d.Cmp(one) >= 0 && d.Cmp(n) < 0 {
			x, y := curve.ScalarBaseMult(d.Bytes())
			return &ecdsa.PrivateKey{
				PublicKey: ecdsa.PublicKey{
					Curve: curve,
					X:     x,
					Y:     y,
				},
				D: d,
			}, nil
		}
	}
	return nil, errors.New("failed to derive valid ECDSA key for SAML request tracker")
}

// RequestTracker returns a source-scoped CookieRequestTracker that binds
// pending AuthnRequest IDs and target URIs in a signed JWT cookie keyed by an
// unguessable 56-character RelayState index (< 80 bytes per SAML 2.0 bindings).
// When the ACS URL uses HTTPS, CookieRequestTracker automatically sets
// SameSite=None and Secure so browsers deliver the cookie on cross-site IdP POSTs.
func RequestTracker(sourceID int64, sp *crewjamsaml.ServiceProvider) (*samlsp.CookieRequestTracker, error) {
	signingKey, err := deriveTrackerSigningKey(conf.Security.SecretKey, sourceID)
	if err != nil {
		return nil, err
	}

	opts := samlsp.Options{
		EntityID:             sp.EntityID,
		URL:                  sp.AcsURL,
		SessionKey:           signingKey,
		IDPMetadata:          sp.IDPMetadata,
		TrackedRequestMaxAge: trackedRequestLifetime,
	}

	sameSite := http.SameSiteDefaultMode
	if sp.AcsURL.Scheme != "https" {
		sameSite = http.SameSiteLaxMode
	}

	return &samlsp.CookieRequestTracker{
		ServiceProvider: sp,
		NamePrefix:      fmt.Sprintf("gogs_saml_%d_", sourceID),
		Codec:           samlsp.DefaultTrackedRequestCodec(opts),
		MaxAge:          trackedRequestLifetime,
		SameSite:        sameSite,
		Path:            sp.AcsURL.Path,
	}, nil
}

// TrackAuthenticationRequest stores the pending AuthnRequest ID and post-login
// redirect URI in a signed cookie and returns the opaque RelayState index.
func TrackAuthenticationRequest(tracker *samlsp.CookieRequestTracker, w http.ResponseWriter, r *http.Request, samlRequestID, redirectURI string) (string, error) {
	reqCopy := r.Clone(r.Context())
	reqCopy.URL = &url.URL{Path: redirectURI}
	if u, err := url.ParseRequestURI(redirectURI); err == nil && strings.HasPrefix(redirectURI, "/") {
		reqCopy.URL = u
	}
	return tracker.TrackRequest(w, reqCopy, samlRequestID)
}

// ExternalAccount extracts a Gogs ExternalAccount from a verified SAML 2.0 assertion.
func (p *Provider) ExternalAccount(assertion *crewjamsaml.Assertion) (*auth.ExternalAccount, error) {
	if assertion == nil {
		return nil, errors.New("SAML assertion is empty")
	}

	nameID := ""
	if assertion.Subject != nil && assertion.Subject.NameID != nil {
		nameID = strings.TrimSpace(assertion.Subject.NameID.Value)
	}

	login := firstAttributeValue(assertion, p.config.LoginAttribute)
	if login == "" {
		login = nameID
	}
	if login == "" {
		return nil, errors.New("SAML assertion contains neither a login attribute nor a Subject NameID")
	}

	email := strings.TrimSpace(firstAttributeValue(assertion, p.config.EmailAttribute))
	if email == "" && strings.Contains(nameID, "@") {
		email = nameID
	}
	if email == "" {
		return nil, errors.Errorf("SAML assertion is missing required email attribute %q", p.config.EmailAttribute)
	}

	username := strings.TrimSpace(firstAttributeValue(assertion, p.config.UsernameAttribute))
	if username == "" {
		username = defaultUsername(login, email)
	}
	if username == "" {
		return nil, errors.New("SAML assertion did not yield a valid username")
	}

	fullName := strings.TrimSpace(firstAttributeValue(assertion, p.config.FullNameAttribute))

	isAdmin := false
	syncAdmin := false
	adminAttr := strings.TrimSpace(p.config.AdminAttribute)
	adminVal := strings.TrimSpace(p.config.AdminValue)
	if adminAttr != "" && adminVal != "" {
		syncAdmin = true
		isAdmin = slices.Contains(attributeValues(assertion, adminAttr), adminVal)
	}

	return &auth.ExternalAccount{
		Login:     login,
		Name:      username,
		FullName:  fullName,
		Email:     email,
		Admin:     isAdmin,
		SyncAdmin: syncAdmin,
	}, nil
}

func attributeValues(assertion *crewjamsaml.Assertion, key string) []string {
	key = strings.TrimSpace(key)
	if key == "" || assertion == nil {
		return nil
	}
	var values []string
	for _, stmt := range assertion.AttributeStatements {
		for _, attr := range stmt.Attributes {
			if attr.Name != key && attr.FriendlyName != key {
				continue
			}
			for _, v := range attr.Values {
				if trimmed := strings.TrimSpace(v.Value); trimmed != "" {
					values = append(values, trimmed)
				}
			}
		}
	}
	return values
}

func firstAttributeValue(assertion *crewjamsaml.Assertion, key string) string {
	vals := attributeValues(assertion, key)
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

func defaultUsername(login, email string) string {
	for _, candidate := range []string{login, email} {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if localPart, _, ok := strings.Cut(candidate, "@"); ok {
			if trimmed := strings.TrimSpace(localPart); trimmed != "" {
				return trimmed
			}
		} else {
			return candidate
		}
	}
	return ""
}
