//go:build !windows

package mssql

import (
	"fmt"
	"os"
	"strings"

	"github.com/microsoft/go-mssqldb/integratedauth/krb5"
	"github.com/microsoft/go-mssqldb/msdsn"
)

// useIntegratedAuth: Windows가 아니면 kinit으로 받은 Kerberos 티켓으로 인증한다.
func useIntegratedAuth(cfg *msdsn.Config) error {
	cache := os.Getenv("KRB5CCNAME")
	if cache == "" {
		cache = fmt.Sprintf("/tmp/krb5cc_%d", os.Getuid())
	}
	cache, isFile := strings.CutPrefix(cache, "FILE:")
	if !isFile && strings.Contains(cache, ":") {
		return fmt.Errorf("Windows authentication: only FILE: Kerberos caches are supported (KRB5CCNAME=%s)", cache)
	}
	cfg.Parameters["authenticator"] = "krb5"
	cfg.Parameters["krb5-credcachefile"] = cache
	if _, err := krb5.AuthProviderFunc.GetIntegratedAuthenticator(*cfg); err != nil {
		return fmt.Errorf("Windows authentication needs a Kerberos ticket (kinit), or give a SQL login with -U: %w", err)
	}
	return nil
}
