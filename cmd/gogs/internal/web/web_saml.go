package web

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
	crewjamsaml "github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
	"github.com/flamego/flamego"
	"github.com/flamego/session"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/auth/saml"
	"gogs.io/gogs/internal/conf"
	"gogs.io/gogs/internal/context"
	"gogs.io/gogs/internal/database"
	"gogs.io/gogs/internal/urlx"
)

const (
	maxSAMLResponseBytes = 1 << 20 // 1 MiB

	samlErrorFailed          = "failed"
	samlErrorConflict        = "conflict"
	samlErrorProhibited      = "prohibited"
	samlErrorInvalidUsername = "invalid_username"
)

func mountSAMLRoutes(f *flamego.Flame) {
	f.Get("/user/saml/{sourceID}", getUserSAMLStart)
	f.Get("/user/saml/{sourceID}/metadata", getUserSAMLMetadata)
	f.Post("/user/saml/{sourceID}/acs", postUserSAMLACS)
}

func samlEndpointURLs(sourceID int64) (metadataURL, acsURL *url.URL, err error) {
	base := strings.TrimRight(conf.Server.ExternalURL, "/")
	if base == "" {
		return nil, nil, errors.New("external URL is not configured")
	}
	metadataURL, err = url.Parse(fmt.Sprintf("%s/user/saml/%d/metadata", base, sourceID))
	if err != nil {
		return nil, nil, errors.Wrap(err, "parse SAML metadata URL")
	}
	acsURL, err = url.Parse(fmt.Sprintf("%s/user/saml/%d/acs", base, sourceID))
	if err != nil {
		return nil, nil, errors.Wrap(err, "parse SAML ACS URL")
	}
	return metadataURL, acsURL, nil
}

func lookupSAMLLoginSource(c flamego.Context, logger *logx.Logger, onlyActivated bool) (*database.LoginSource, bool, error) {
	sourceID, err := strconv.ParseInt(c.Param("sourceID"), 10, 64)
	if err != nil || sourceID <= 0 {
		return nil, false, nil
	}
	source, err := database.Handle.LoginSources().GetByID(c.Request().Context(), sourceID)
	if err != nil {
		if database.IsErrLoginSourceNotExist(err) {
			return nil, false, nil
		}
		logger.Error("Failed to get SAML login source", "loginSourceID", sourceID, "error", err)
		return nil, false, errors.Wrap(err, "get SAML login source")
	}
	if !source.IsSAML() || (onlyActivated && !source.IsActived) {
		return nil, false, nil
	}
	return source, true, nil
}

func redirectSAMLError(c flamego.Context, code, redirectTo string) {
	q := url.Values{}
	q.Set("saml_error", code)
	if redirectTo != "" && urlx.IsSameSite(redirectTo) {
		q.Set("redirect_to", redirectTo)
	}
	c.Redirect(conf.Server.Subpath+"/user/sign-in?"+q.Encode(), http.StatusSeeOther)
}

func getUserSAMLMetadata(c flamego.Context, logger *logx.Logger, viewer *database.User, pages webAppPages) {
	w := c.ResponseWriter()
	r := c.Request().Request

	source, ok, err := lookupSAMLLoginSource(c, logger, false)
	if err != nil {
		pages.Error(w, r, viewer, err)
		return
	}
	if !ok {
		pages.NotFound(c)
		return
	}

	metadataURL, acsURL, err := samlEndpointURLs(source.ID)
	if err != nil {
		logger.Error("Failed to build SAML endpoint URLs", "loginSourceID", source.ID, "error", err)
		pages.Error(w, r, viewer, err)
		return
	}

	sp, err := source.SAMLProvider().ServiceProvider(r.Context(), metadataURL, acsURL, false)
	if err != nil {
		logger.Error("Failed to build SAML service provider for metadata", "loginSourceID", source.ID, "error", err)
		pages.Error(w, r, viewer, err)
		return
	}

	payload, err := xml.MarshalIndent(sp.Metadata(), "", "  ")
	if err != nil {
		logger.Error("Failed to marshal SAML metadata XML", "loginSourceID", source.ID, "error", err)
		pages.Error(w, r, viewer, err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/samlmetadata+xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(xml.Header))
	_, _ = w.Write(payload)
}

func getUserSAMLStart(c flamego.Context, logger *logx.Logger, viewer *database.User, pages webAppPages) {
	w := c.ResponseWriter()
	r := c.Request().Request

	redirectTo := r.URL.Query().Get("redirect_to")
	if !urlx.IsSameSite(redirectTo) {
		redirectTo = ""
	}
	if viewer != nil {
		target := redirectTo
		if target == "" {
			target = cmp.Or(conf.Server.Subpath, "/")
		}
		c.Redirect(target, http.StatusSeeOther)
		return
	}

	source, ok, err := lookupSAMLLoginSource(c, logger, true)
	if err != nil {
		pages.Error(w, r, viewer, err)
		return
	}
	if !ok {
		pages.NotFound(c)
		return
	}

	metadataURL, acsURL, err := samlEndpointURLs(source.ID)
	if err != nil {
		logger.Error("Failed to build SAML endpoint URLs", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, redirectTo)
		return
	}

	sp, err := source.SAMLProvider().ServiceProvider(r.Context(), metadataURL, acsURL, true)
	if err != nil {
		logger.Error("Failed to initialize SAML service provider", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, redirectTo)
		return
	}

	binding := crewjamsaml.HTTPRedirectBinding
	bindingLocation := sp.GetSSOBindingLocation(binding)
	if bindingLocation == "" {
		binding = crewjamsaml.HTTPPostBinding
		bindingLocation = sp.GetSSOBindingLocation(binding)
	}
	if bindingLocation == "" {
		logger.Error("SAML IdP metadata has neither HTTP-Redirect nor HTTP-POST SSO binding", "loginSourceID", source.ID)
		redirectSAMLError(c, samlErrorFailed, redirectTo)
		return
	}

	authReq, err := sp.MakeAuthenticationRequest(bindingLocation, binding, crewjamsaml.HTTPPostBinding)
	if err != nil {
		logger.Error("Failed to build SAML authentication request", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, redirectTo)
		return
	}

	tracker, err := saml.RequestTracker(source.ID, sp)
	if err != nil {
		logger.Error("Failed to initialize SAML request tracker", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, redirectTo)
		return
	}

	trackedTarget := redirectTo
	if trackedTarget == "" {
		trackedTarget = cmp.Or(conf.Server.Subpath, "/")
	}
	relayState, err := saml.TrackAuthenticationRequest(tracker, w, r, authReq.ID, trackedTarget)
	if err != nil {
		logger.Error("Failed to track SAML authentication request", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, redirectTo)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	if binding == crewjamsaml.HTTPRedirectBinding {
		redirectURL, err := authReq.Redirect(relayState, sp)
		if err != nil {
			logger.Error("Failed to build SAML redirect URL", "loginSourceID", source.ID, "error", err)
			redirectSAMLError(c, samlErrorFailed, redirectTo)
			return
		}
		http.Redirect(w, r, redirectURL.String(), http.StatusFound)
		return
	}

	w.Header().Set("Content-Security-Policy", "default-src; script-src 'sha256-AjPdJSbZmeWHnEc5ykvJFay8FTWeTeRbs9dutfZ0HqE='; reflected-xss block; referrer no-referrer;")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<!DOCTYPE html><html><body>`))
	_, _ = w.Write(authReq.Post(relayState))
	_, _ = w.Write([]byte(`</body></html>`))
}

func postUserSAMLACS(c flamego.Context, logger *logx.Logger, store session.Store, sess session.Session, viewer *database.User, pages webAppPages) {
	w := c.ResponseWriter()
	r := c.Request().Request

	source, ok, err := lookupSAMLLoginSource(c, logger, true)
	if err != nil {
		pages.Error(w, r, viewer, err)
		return
	}
	if !ok {
		pages.NotFound(c)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxSAMLResponseBytes)
	if err := r.ParseForm(); err != nil {
		logger.Warn("Failed to parse SAML ACS form", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, "")
		return
	}

	metadataURL, acsURL, err := samlEndpointURLs(source.ID)
	if err != nil {
		logger.Error("Failed to build SAML endpoint URLs", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, "")
		return
	}

	provider := source.SAMLProvider()
	sp, err := provider.ServiceProvider(r.Context(), metadataURL, acsURL, true)
	if err != nil {
		logger.Error("Failed to initialize SAML service provider for ACS", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, "")
		return
	}

	tracker, err := saml.RequestTracker(source.ID, sp)
	if err != nil {
		logger.Error("Failed to initialize SAML request tracker for ACS", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, "")
		return
	}

	relayState := r.Form.Get("RelayState")
	if relayState == "" {
		logger.Warn("Rejected unsolicited SAML response without RelayState", "loginSourceID", source.ID)
		redirectSAMLError(c, samlErrorFailed, "")
		return
	}

	tracked, err := tracker.GetTrackedRequest(r, relayState)
	if err != nil || tracked == nil || tracked.SAMLRequestID == "" {
		logger.Warn("Rejected SAML response without matching tracked request", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, "")
		return
	}
	_ = tracker.StopTrackingRequest(w, r, relayState)

	redirectTo := tracked.URI
	if !urlx.IsSameSite(redirectTo) {
		redirectTo = ""
	}

	// Present the externally configured ACS URL on a request copy while keeping
	// the parsed form so reverse-proxy deployments validate Destination cleanly.
	parseReq := borrowRequestWithURL(r, acsURL)
	assertion, err := sp.ParseResponse(parseReq, []string{tracked.SAMLRequestID})
	if err != nil {
		var invalidResp *crewjamsaml.InvalidResponseError
		if errors.As(err, &invalidResp) {
			logger.Warn("Rejected invalid SAML response", "loginSourceID", source.ID, "error", invalidResp.PrivateErr)
		} else {
			logger.Warn("Rejected SAML response", "loginSourceID", source.ID, "error", err)
		}
		redirectSAMLError(c, samlErrorFailed, redirectTo)
		return
	}

	extAccount, err := provider.ExternalAccount(assertion)
	if err != nil {
		logger.Warn("Failed to extract external account from SAML assertion", "loginSourceID", source.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, redirectTo)
		return
	}

	u, err := database.Handle.Users().AuthenticateExternalAccount(r.Context(), extAccount, source.ID)
	if err != nil {
		switch {
		case database.IsErrUserAlreadyExist(err), database.IsErrEmailAlreadyUsed(err):
			logger.Warn("SAML account conflicts with existing user or email", "loginSourceID", source.ID, "login", extAccount.Login, "error", err)
			redirectSAMLError(c, samlErrorConflict, redirectTo)
		case database.IsErrNameNotAllowed(err):
			logger.Warn("SAML account username is not allowed", "loginSourceID", source.ID, "username", extAccount.Name, "error", err)
			redirectSAMLError(c, samlErrorInvalidUsername, redirectTo)
		default:
			logger.Error("Failed to authenticate external SAML account", "loginSourceID", source.ID, "login", extAccount.Login, "error", err)
			redirectSAMLError(c, samlErrorFailed, redirectTo)
		}
		return
	}

	if u.ProhibitLogin || u.IsDisabled() {
		redirectSAMLError(c, samlErrorProhibited, redirectTo)
		return
	}

	if database.Handle.TwoFactors().IsEnabled(r.Context(), logger, u.ID) {
		// Drop any pre-existing authenticated session state before starting the
		// pending MFA challenge.
		sess.Flush()
		sess.Set("mfaUserID", u.ID)
		sess.Set("mfaPasswordFingerprint", context.PasswordFingerprint(u))
		mfaPath := conf.Server.Subpath + "/user/mfa"
		if redirectTo != "" {
			q := url.Values{}
			q.Set("redirect_to", redirectTo)
			mfaPath += "?" + q.Encode()
		}
		c.Redirect(mfaPath, http.StatusSeeOther)
		return
	}

	if err := completeSignIn(w, r, store, sess, u); err != nil {
		logger.Error("Failed to complete SAML sign-in", "userID", u.ID, "error", err)
		redirectSAMLError(c, samlErrorFailed, redirectTo)
		return
	}

	target := redirectTo
	if target == "" {
		target = cmp.Or(conf.Server.Subpath, "/")
	}
	c.Redirect(target, http.StatusSeeOther)
}

func borrowRequestWithURL(r *http.Request, target *url.URL) *http.Request {
	cloned := r.Clone(r.Context())
	urlCopy := *target
	cloned.URL = &urlCopy
	cloned.Host = target.Host
	cloned.Form = r.Form
	cloned.PostForm = r.PostForm
	return cloned
}

var _ samlsp.RequestTracker = (*samlsp.CookieRequestTracker)(nil)
