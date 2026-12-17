package oracle

import (
	"context"
	"fmt"
	"strings"

	"dbtop/internal/core"

	"github.com/spf13/pflag"
)

// Version은 빌드할 때 -ldflags "-X dbtop/internal/oracle.Version=…"로 바꿀 수 있다.
var Version = "0.3.0"

const usageHead = `usage: oracletop [options] [TARGET ...]

innotop-style real-time monitor for Oracle Database (19c or later)

  TARGET  server address, or server / group name from the config file
          [default: config 'default' or env ORACLE_SERVER]

options:
`

const usageTail = `
MODES: Q sessions, T transactions, L blocking / lock waits, W wait events,
       S status over time, B memory, redo & undo, R Data Guard, I file I/O,
       P top SQL (cursor cache), D tablespaces, A all servers

SERVERS: a target is a server address, or a server / group name from the config file
  (~/.oracletop.ini, or --config / ORACLETOP_CONFIG). See --list.
  address:  [user@]host[:port]/service        (port 1521 by default)
            [user@]host:port:SID
            oracle://[user[:password]@]host[:port]/service[?OPTION=value&...]
  Connect to the CDB root to see every PDB, or to a PDB to see only that PDB.
  OPTION:   SSL=enable, SSL_VERIFY=false, WALLET=dir (TCPS); ENCRYPTION=required,
            DATA_INTEGRITY=required (native encryption); ROLE=sysdba; SID=name

PASSWORDS are never read from the config file. Lookup order:
  -P, password_env, ORACLETOP_PASSWORD_<NAME>, ORACLE_PASSWORD, keyring, prompt

Diagnostics Pack and Tuning Pack views (ASH, AWR, SQL Monitor) are never queried.

EXAMPLES:
  oracletop c##monitor@db1/ORCLCDB            (password from env / prompt)
  oracletop monitor@db1:1521/orclpdb1
  oracletop sys@db1/ORCLCDB --role sysdba
  oracletop prod-db1                          (name from the config file)
  oracletop -g prod                           (every server in group prod)
  oracletop c##monitor@scan/ORCLCDB --expand  (one entry per RAC instance)
  oracletop -b -m S -c 10 -i 1 prod-db1       (vmstat-like batch output)
  oracletop -b -m A -g prod -c 0 -i 10        (all servers, every 10s)
`

// friendlyError는 흔한 접속 실패를 짧고 조치 가능한 메시지로 바꾼다.
func friendlyError(server string, err error) string {
	msg := err.Error()
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(msg, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("ORA-01017", "ORA-1017"):
		return fmt.Sprintf("%s: login failed (%s).\n"+
			"  Check the user / password. Common users of a CDB start with c##, and a PDB's local user\n"+
			"  must connect to that PDB's service.", server, msg)
	case has("ORA-28000"):
		return fmt.Sprintf("%s: the account is locked (%s).", server, msg)
	case has("ORA-28009"):
		return fmt.Sprintf("%s: connect as SYSDBA (%s).\n  Add --role sysdba.", server, msg)
	case has("ORA-12514", "ORA-12505", "ORA-12521"):
		return fmt.Sprintf("%s: the listener does not know this service (%s).\n"+
			"  Check the service name (lsnrctl status), or use host:port:SID.", server, msg)
	case has("ORA-00942", "ORA-01031", "ORA-942", "ORA-1031", "ORA-01045", "ORA-1045"):
		return fmt.Sprintf("%s: not authorized (%s).\n"+
			"  The user needs CREATE SESSION and SELECT_CATALOG_ROLE, plus ALTER SYSTEM to kill sessions.", server, msg)
	case has("ORA-12541", "ORA-12564", "timeout", "refused", "no such host", "cannot connect"):
		return fmt.Sprintf("%s: cannot connect (%s).\n"+
			"  Check host / port / service name, firewall, and that the listener is running.", server, msg)
	}
	return fmt.Sprintf("cannot query %s: %s", server, msg)
}

// openTargets는 접속 대상마다 수집기를 만들고, expand 대상은 RAC 인스턴스로 펼친다.
// 인스턴스 탐색에 실패하면 경고하고 시드 연결만 쓴다.
func openTargets(ctx context.Context, targets []target) []core.Opened {
	lists := make([][]core.Opened, len(targets))
	warnings := make([]string, len(targets))
	core.Parallel(len(targets), func(i int) {
		t, seed := targets[i], NewCollector(targets[i].opts)
		lists[i] = []core.Opened{{Name: t.label, C: seed}}
		if !t.expand {
			return
		}
		names, err := seed.instances(ctx)
		if err != nil {
			warnings[i] = fmt.Sprintf("%s: cannot list RAC instances (%v); monitoring one instance only", t.label, err)
			return
		}
		if len(names) < 2 {
			return // 단일 인스턴스
		}
		seed.Close()
		lists[i] = nil
		for _, n := range names {
			o := t.opts
			o.Instance = n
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
	var password string
	var flags *pflag.FlagSet
	return core.Main(&core.Tool{
		Spec: Spec, Version: Version, UsageHead: usageHead, UsageTail: usageTail, Friendly: friendlyError,
		ConfigHelp: "default ~/.oracletop.ini or env ORACLETOP_CONFIG",
		Flags: func(f *pflag.FlagSet) {
			flags = f
			f.BoolVar(&cli.expand, "expand", false, "monitor every RAC instance separately")
			f.StringVarP(&cli.user, "user", "U", "", "user name (overrides the address / config)")
			f.StringVarP(&password, "password", "P", "", "password (overrides everything else)")
			f.StringVarP(&cli.service, "service", "s", "", "service name (overrides the address / config)")
			f.StringVar(&cli.role, "role", "", "administrative privilege: "+strings.Join(roles, ", "))
		},
		Load: func(path string) (*core.Loaded, error) {
			var err error
			if cli.role, err = parseRole(cli.role); err != nil {
				return nil, fmt.Errorf("--%w", err)
			}
			if flags.Changed("password") {
				cli.password = &password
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
