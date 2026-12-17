package mssql

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"dbtop/internal/core"

	"github.com/spf13/pflag"
)

// Version은 빌드할 때 -ldflags "-X dbtop/internal/mssql.Version=…"로 바꿀 수 있다.
var Version = "0.2.1"

const usageHead = `usage: mssqltop [options] [TARGET ...]

innotop-style real-time monitor for Microsoft SQL Server

  TARGET  server address, or server / group name from the config file
          [default: config 'default', env MSSQL_SERVER, or localhost]

options:
`

const usageTail = `
MODES: Q queries, T transactions, L blocking / lock waits, W wait statistics,
       S status over time, B memory & buffer pool, R Always On replicas,
       I file I/O, P top queries (plan cache), D databases, A all servers

SERVERS: a target is a server address, or a server / group name from the config file
  (~/.mssqltop.ini, or --config / MSSQLTOP_CONFIG). See --list.
  address:  [user@]host[,port | :port | \instance]
            mssql://[user[:password]@]host[:port][/database][?ODBC_KEY=value&...]
  Without a user name, Windows authentication is used (a Kerberos ticket on Linux / macOS).

PASSWORDS are never read from the config file. Lookup order:
  -P, password_env, MSSQLTOP_PASSWORD_<NAME>, MSSQL_PASSWORD, keyring, prompt

EXAMPLES:
  mssqltop                                    (MSSQL_SERVER or localhost, Windows auth)
  mssqltop db1\SQL2022 --trust-cert
  mssqltop monitor@db1,1433                   (SQL login, password from env / prompt)
  mssqltop prod-ag                            (name from the config file)
  mssqltop -g prod                            (every server in group prod)
  mssqltop ag-listener --expand               (one entry per availability replica)
  mssqltop db1 db2 db3                        (press n / w to switch, A for overview)
  mssqltop -b -m S -c 10 -i 1                 (vmstat-like batch output)
  mssqltop -b -m A -g prod -c 0 -i 10         (all servers, every 10s)
`

var errorCodeRe = regexp.MustCompile(`\((\d+)\)`)

// friendlyError는 흔한 접속 실패를 짧고 조치 가능한 메시지로 바꾼다.
func friendlyError(server string, err error) string {
	msg := err.Error()
	low := strings.ToLower(msg)
	// 서버 메시지는 로그인의 언어로 나오므로 가능하면 오류 번호로 판별한다.
	codes := map[string]bool{}
	for _, m := range errorCodeRe.FindAllStringSubmatch(msg, -1) {
		codes[m[1]] = true
	}
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(low, s) {
				return true
			}
		}
		return false
	}
	switch {
	case codes["18456"] || has("login failed"):
		return fmt.Sprintf("%s: login failed (%s).\n"+
			"  Check the user / password, or use Windows authentication (no user, or -E):\n"+
			"    mssqltop HOST -U USER            (password from MSSQL_PASSWORD or prompt)\n"+
			"    or set user / password_env for the server in ~/.mssqltop.ini", server, msg)
	case has("not supported", "cannot parse", "kerberos"): // 설정 문제: 메시지만으로 충분하다
		return fmt.Sprintf("%s: %s", server, msg)
	case has("certificate", "ssl", "tls"):
		return fmt.Sprintf("%s: TLS certificate is not trusted (%s).\n"+
			"  Connections are encrypted by default. For self-signed certificates use --trust-cert\n"+
			"  (or trust_cert = yes in the config), or --encrypt no on trusted networks.", server, msg)
	case codes["300"] || (has("view server") && has("permission")):
		return fmt.Sprintf("%s: not authorized (%s).\n"+
			"  The login needs VIEW SERVER STATE (SQL 2022+: VIEW SERVER PERFORMANCE STATE),\n"+
			"  plus ALTER ANY CONNECTION to kill sessions.", server, msg)
	case has("timeout", "cannot connect"):
		return fmt.Sprintf("%s: cannot connect (%s).\n"+
			"  Check host / port / instance name, firewall, and that TCP/IP is enabled\n"+
			"  (named instances need the SQL Server Browser service or an explicit port: host,1433).", server, msg)
	}
	return fmt.Sprintf("cannot query %s: %s", server, msg)
}

// openTargets는 접속 대상마다 수집기를 만들고, expand 대상은 가용성 그룹 복제본으로 펼친다.
// 복제본 탐색에 실패하면 경고하고 시드 연결만 쓴다.
func openTargets(ctx context.Context, targets []target) []core.Opened {
	lists := make([][]core.Opened, len(targets))
	warnings := make([]string, len(targets))
	core.Parallel(len(targets), func(i int) {
		t, seed := targets[i], NewCollector(targets[i].opts)
		lists[i] = []core.Opened{{Name: t.label, C: seed}}
		if !t.expand {
			return
		}
		names, err := seed.replicas(ctx)
		if err != nil {
			warnings[i] = fmt.Sprintf("%s: cannot list availability replicas (%v); monitoring the seed only", t.label, err)
			return
		}
		if len(names) == 0 {
			warnings[i] = t.label + ": not part of an availability group; monitoring it directly"
			return
		}
		seed.Close()
		lists[i] = nil
		for _, n := range names {
			o := t.opts
			o.Server = n
			lists[i] = append(lists[i], core.Opened{Name: t.label + "/" + n, C: NewCollector(o)})
		}
	})
	var out []core.Opened
	for i, list := range lists {
		if warnings[i] != "" && ctx.Err() == nil {
			core.Warnf("%s", warnings[i])
		}
		out = append(out, list...)
	}
	return core.Dedup(out)
}

// Main은 종료 코드를 돌려준다.
func Main(args []string) int {
	var cli cliAuth
	var password, driver string
	var trust bool
	var flags *pflag.FlagSet
	return core.Main(&core.Tool{
		Spec: Spec, Version: Version, UsageHead: usageHead, UsageTail: usageTail, Friendly: friendlyError,
		ConfigHelp: "default ~/.mssqltop.ini or env MSSQLTOP_CONFIG",
		Flags: func(f *pflag.FlagSet) {
			flags = f
			f.BoolVar(&cli.expand, "expand", false, "monitor every availability group replica separately")
			f.StringVarP(&cli.user, "user", "U", "", "SQL login (overrides the address / config)")
			f.StringVarP(&password, "password", "P", "", "password (overrides everything else)")
			f.BoolVarP(&cli.windowsAuth, "windows-auth", "E", false, "use Windows authentication even if a user is configured")
			f.StringVarP(&cli.database, "database", "d", "", "database to connect to (default master)")
			f.StringVar(&cli.encrypt, "encrypt", "", "Encrypt setting: "+strings.Join(encryptModes, ", ")+" (default mandatory)")
			f.BoolVar(&trust, "trust-cert", false, "TrustServerCertificate=yes (self-signed certificates)")
			f.StringVar(&driver, "driver", "", "ignored (no ODBC driver is needed)")
		},
		Load: func(path string) (*core.Loaded, error) {
			var err error
			if cli.encrypt, err = parseEncrypt(cli.encrypt); err != nil {
				return nil, fmt.Errorf("--%w", err)
			}
			if flags.Changed("password") {
				cli.password = &password
			}
			if flags.Changed("trust-cert") {
				cli.trustCert = &trust
			}
			cfg, err := loadConfig(path)
			if err != nil {
				return nil, err
			}
			return &core.Loaded{Interval: cfg.Interval, Mode: cfg.Mode, Idle: cfg.Idle, List: describe(cfg),
				Open: func(ctx context.Context, names, groups []string) ([]core.Opened, error) {
					pw := core.NewPasswordSource(ctx, AppName, func() string { return "" })
					targets, err := resolve(names, groups, cfg, cli, pw)
					if err != nil || ctx.Err() != nil {
						return nil, err
					}
					return openTargets(ctx, targets), nil
				}}, nil
		},
	}, args)
}
