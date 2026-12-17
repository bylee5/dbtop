package mssql

import "github.com/microsoft/go-mssqldb/msdsn"

// useIntegratedAuth: Windows에서는 드라이버가 현재 로그인한 사용자(SSPI)로 인증한다.
func useIntegratedAuth(*msdsn.Config) error { return nil }
