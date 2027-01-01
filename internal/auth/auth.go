package auth

import (
	"fmt"

	"github.com/cockroachdb/errors"
	"unknwon.dev/x/logx"

	"gogs.io/gogs/internal/errx"
)

type Type int

// Note: New types must be appended to the end of the list to maintain backward compatibility.
const (
	None  Type = iota
	Plain      // 1
	LDAP       // 2
	SMTP       // 3
	PAM        // 4
	DLDAP      // 5
	// Removed is the type of GitHub sources, whose support is removed. Stored
	// sources of this type are ignored.
	Removed // 6
	SAML    // 7

	Mock Type = 999
)

// Name returns the human-readable name for given authentication type.
func Name(typ Type) string {
	return map[Type]string{
		LDAP:  "LDAP (via BindDN)",
		DLDAP: "LDAP (simple auth)", // Via direct bind
		SMTP:  "SMTP",
		PAM:   "PAM",
		SAML:  "SAML 2.0",
	}[typ]
}

var _ errx.NotFound = (*ErrBadCredentials)(nil)

type ErrBadCredentials struct {
	Args errx.Args
}

// IsErrBadCredentials returns true if the underlying error has the type
// ErrBadCredentials.
func IsErrBadCredentials(err error) bool {
	return errors.As(err, &ErrBadCredentials{})
}

func (err ErrBadCredentials) Error() string {
	return fmt.Sprintf("bad credentials: %v", err.Args)
}

func (ErrBadCredentials) NotFound() bool {
	return true
}

// ExternalAccount contains queried information returned by an authentication provider
// for an external account.
type ExternalAccount struct {
	// REQUIRED: The login to be used for authenticating against the provider.
	Login string
	// REQUIRED: The username of the account.
	Name string
	// The full name of the account.
	FullName string
	// The email address of the account.
	Email string
	// The location of the account.
	Location string
	// The website of the account.
	Website string
	// Whether the user should be prompted as a site admin.
	Admin bool
	// Whether Admin reflects an authoritative admin mapping that should be
	// synchronized on subsequent sign-ins.
	SyncAdmin bool
}

// Provider defines an authentication provider which authenticates against an
// external identity provider and queries external account information.
type Provider interface {
	// Authenticate performs authentication against an external identity provider
	// using given credentials and returns queried information of the external account.
	Authenticate(logger *logx.Logger, login, password string) (*ExternalAccount, error)

	// Config returns the underlying configuration of the authentication provider.
	Config() any
	// HasTLS returns true if the authentication provider supports TLS.
	HasTLS() bool
	// UseTLS returns true if the authentication provider is configured to use TLS.
	UseTLS() bool
	// SkipTLSVerify returns true if the authentication provider is configured to skip TLS verification.
	SkipTLSVerify() bool
}
