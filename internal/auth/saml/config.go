package saml

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/url"
	"strings"

	"github.com/cockroachdb/errors"
	dsig "github.com/russellhaering/goxmldsig"
)

// ValidationError identifies the Config field that failed validation.
type ValidationError struct {
	Field string
	Err   error
}

func (e *ValidationError) Error() string {
	return e.Err.Error()
}

func (e *ValidationError) Unwrap() error {
	return e.Err
}

// Config contains configuration for SAML 2.0 Service Provider authentication.
//
// ⚠️ WARNING: Change to the field name must preserve the INI key name for backward compatibility.
type Config struct {
	IDPMetadataURL             string `ini:"idp_metadata_url"`
	ServiceProviderIssuer      string `ini:"service_provider_issuer"`
	ServiceProviderCertificate string `ini:"service_provider_certificate"`
	ServiceProviderPrivateKey  string `ini:"service_provider_private_key"`
	LoginAttribute             string `ini:"login_attribute"`
	UsernameAttribute          string `ini:"username_attribute"`
	EmailAttribute             string `ini:"email_attribute"`
	FullNameAttribute          string `ini:"full_name_attribute"`
	AdminAttribute             string `ini:"admin_attribute"`
	AdminValue                 string `ini:"admin_value"`
	SkipVerify                 bool   `ini:"skip_verify"`
}

func (c *Config) metadataURL() (*url.URL, error) {
	raw := strings.TrimSpace(c.IDPMetadataURL)
	if raw == "" {
		return nil, &ValidationError{
			Field: "idpMetadataURL",
			Err:   errors.New("IdP metadata URL is required"),
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, &ValidationError{
			Field: "idpMetadataURL",
			Err:   errors.New("IdP metadata URL must be a valid HTTP or HTTPS URL"),
		}
	}
	return parsed, nil
}

func (c *Config) signingCredentials() (crypto.Signer, *x509.Certificate, string, error) {
	certPEM := strings.TrimSpace(c.ServiceProviderCertificate)
	keyPEM := strings.TrimSpace(c.ServiceProviderPrivateKey)
	if certPEM == "" && keyPEM == "" {
		return nil, nil, "", nil
	}
	if certPEM == "" {
		return nil, nil, "", &ValidationError{
			Field: "serviceProviderCertificate",
			Err:   errors.New("service provider certificate is required when a private key is set"),
		}
	}
	if keyPEM == "" {
		return nil, nil, "", &ValidationError{
			Field: "serviceProviderPrivateKey",
			Err:   errors.New("service provider private key is required when a certificate is set"),
		}
	}

	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		field := "serviceProviderCertificate"
		if block, _ := pem.Decode([]byte(certPEM)); block != nil {
			if _, parseErr := x509.ParseCertificate(block.Bytes); parseErr == nil {
				field = "serviceProviderPrivateKey"
			}
		}
		return nil, nil, "", &ValidationError{
			Field: field,
			Err:   errors.Wrap(err, "parse service provider certificate and private key"),
		}
	}
	if len(pair.Certificate) == 0 {
		return nil, nil, "", &ValidationError{
			Field: "serviceProviderCertificate",
			Err:   errors.New("service provider certificate does not contain an X.509 certificate"),
		}
	}

	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, nil, "", &ValidationError{
			Field: "serviceProviderCertificate",
			Err:   errors.Wrap(err, "parse service provider certificate"),
		}
	}

	switch key := pair.PrivateKey.(type) {
	case *rsa.PrivateKey:
		return key, leaf, dsig.RSASHA256SignatureMethod, nil
	case *ecdsa.PrivateKey:
		return key, leaf, dsig.ECDSASHA256SignatureMethod, nil
	default:
		return nil, nil, "", &ValidationError{
			Field: "serviceProviderPrivateKey",
			Err:   errors.Errorf("unsupported service provider private key type %T (use RSA or ECDSA)", pair.PrivateKey),
		}
	}
}

// Validate checks that the SAML configuration has a valid HTTP/HTTPS IdP
// metadata URL, email attribute mapping, and matching SP certificate/key pair
// when request signing is configured.
func (c *Config) Validate() error {
	if _, err := c.metadataURL(); err != nil {
		return err
	}
	if strings.TrimSpace(c.EmailAttribute) == "" {
		return &ValidationError{
			Field: "emailAttribute",
			Err:   errors.New("email attribute is required"),
		}
	}
	if strings.TrimSpace(c.AdminValue) != "" && strings.TrimSpace(c.AdminAttribute) == "" {
		return &ValidationError{
			Field: "adminAttribute",
			Err:   errors.New("admin attribute is required when admin value is set"),
		}
	}
	if strings.TrimSpace(c.AdminAttribute) != "" && strings.TrimSpace(c.AdminValue) == "" {
		return &ValidationError{
			Field: "adminValue",
			Err:   errors.New("admin value is required when admin attribute is set"),
		}
	}
	_, _, _, err := c.signingCredentials()
	return err
}
