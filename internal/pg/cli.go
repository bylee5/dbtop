package pg

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dbtop/internal/core"

	"github.com/spf13/pflag"
)

// Version은 빌드할 때 -ldflags "-X dbtop/internal/pg.Version=…"로 바꿀 수 있다.
var Version = "0.2.1"

const usageHead = `usage: postgresqltop [options] [TARGET ...]

innotop-style real-time monitor for PostgreSQL

  TARGET  server address, or server / group name from the config file
          [default: config 'default', or libpq defaults (PGHOST, ...)]

options:
`

const usageTail = `
MODES: Q queries, T transactions, L blocking / lock waits, W wait events,
       S status over time, B buffers / checkpoints / WAL, R replication,
       I table I/O, P top statements (pg_stat_statements), D databases,
       V vacuum / wraparound, A all servers

SERVERS: a target is a server address, or a server / group name from the config file
  (~/.postgresqltop.ini, or --config / POSTGRESQLTOP_CONFIG). See --list.
  address:  [user@]host[:port][/dbname]
            /unix/socket/dir[:port]
            postgresql://[user[:password]@][host][:port][/dbname][?sslmode=require&...]
  Without a target, libpq defaults are used (PGHOST, PGPORT, PGUSER, unix socket).

PASSWORDS are never read from the config file. Lookup order:
  -P, password_env, POSTGRESQLTOP_PASSWORD_<NAME>, keyring, PGPASSWORD / ~/.pgpass,
  then a prompt if the server asks for one

EXAMPLES:
  postgresqltop                                   (libpq defaults, like psql)
  postgresqltop db1                               (db1:5432, database postgres)
  postgresqltop monitor@db1:5433/appdb            (user, port and database)
  postgresqltop "postgresql://monitor@db1/postgres?sslmode=require"
  postgresqltop prod-primary                      (name from the config file)
  postgresqltop -g prod                           (every server in group prod)
  postgresqltop pg-primary --expand               (also every streaming standby)
  postgresqltop db1 db2 db3                       (press n / w to switch, A for overview)
  postgresqltop -b -m S -c 10 -i 1                (vmstat-like batch output)
  postgresqltop -b -m A -g prod -c 0 -i 10        (all servers, every 10s)
`

// friendlyError는 흔한 접속 실패를 짧고 조치 가능한 메시지로 바꾼다.
func friendlyError(server string, err error) string {
	msg := err.Error()
	low := strings.ToLower(msg)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(low, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("password authentication failed", "no password supplied"):
		return fmt.Sprintf("%s: authentication failed (%s).\n"+
			"  Check the user / password:\n"+
			"    postgresqltop HOST -U USER        (password from PGPASSWORD, ~/.pgpass or prompt)\n"+
			"    or set user / password_env for the server in ~/.postgresqltop.ini", server, msg)
	case has("pg_hba.conf"):
		return fmt.Sprintf("%s: rejected by pg_hba.conf (%s).\n"+
			"  Add a host line for this client / user / database to pg_hba.conf and reload,\n"+
			"  or use --sslmode require if only hostssl entries exist.", server, msg)
	case has("does not exist") && has("database"):
		return fmt.Sprintf("%s: %s\n  Choose an existing database with -d (default: postgres).", server, msg)
	case has("tls", "ssl", "certificate"):
		return fmt.Sprintf("%s: SSL problem (%s).\n"+
			"  Use --sslmode (disable / prefer / require / verify-full) or set sslrootcert in params.", server, msg)
	case has("permission denied", "must be"):
		return fmt.Sprintf("%s: not authorized (%s).\n"+
			"  Grant the monitoring role pg_monitor (GRANT pg_monitor TO monitor),\n"+
			"  plus pg_signal_backend to cancel / terminate other users' backends.", server, msg)
	case has("dial error", "refused", "timeout", "deadline exceeded", "no such host", "no such file"):
		return fmt.Sprintf("%s: cannot connect (%s).\n"+
			"  Check host / port, firewall, listen_addresses and that PostgreSQL is running.", server, msg)
	}
	return fmt.Sprintf("cannot query %s: %s", server, msg)
}

func probe(ctx context.Context, list []core.Opened, keys []string, pw *core.PasswordSource) {
	ps := make([]core.Prober, len(list))
	for i := range list {
		ps[i] = list[i].C.(*Collector)
	}
	for i, err := range core.Probe(ctx, ps, keys, pw) {
		list[i].Err, list[i].Probed = err, true
	}
}

// openTargets는 접속 대상마다 수집기를 만들고 접속해 본 뒤, expand 대상은 스트리밍 복제본도 추가한다.
// 복제본은 프라이머리의 pg_stat_replication.client_addr에 같은 포트·인증 정보로 접속한다.
func openTargets(ctx context.Context, targets []target, pw *core.PasswordSource) []core.Opened {
	var seeds, extra []core.Opened
	var keys, extraKeys []string
	for _, t := range targets {
		seeds = append(seeds, core.Opened{Name: t.label, C: NewCollector(t.opts)})
		keys = append(keys, t.key)
	}
	probe(ctx, seeds, keys, pw)
	for i, t := range targets {
		if !t.expand {
			continue
		}
		if seeds[i].Err != nil {
			core.Warnf("%s: cannot list standbys (not connected); monitoring it only", t.label)
			continue
		}
		seed := seeds[i].C.(*Collector)
		addrs, err := seed.replicas(ctx)
		if err != nil {
			core.Warnf("%s: cannot list standbys (%v); monitoring it only", t.label, err)
			continue
		}
		if len(addrs) == 0 {
			core.Warnf("%s: no streaming standbys with a TCP address are attached", t.label)
		}
		for _, addr := range addrs {
			o := seed.opts // 물어본 비밀번호도 함께 쓴다
			o.Host = addr
			name := t.label + "/" + addr
			extra = append(extra, core.Opened{Name: name, C: NewCollector(o)})
			extraKeys = append(extraKeys, name)
		}
	}
	probe(ctx, extra, extraKeys, pw)
	for _, e := range extra {
		if e.Err != nil {
			core.Warnf("%s: %v", e.Name, e.Err)
		}
	}
	return core.Dedup(append(seeds, extra...))
}

// Main은 종료 코드를 돌려준다.
func Main(args []string) int {
	var cli cliAuth
	var password string
	var flags *pflag.FlagSet
	return core.Main(&core.Tool{
		Spec: Spec, Version: Version, UsageHead: usageHead, UsageTail: usageTail, Friendly: friendlyError,
		ConfigHelp: "default ~/.postgresqltop.ini or env POSTGRESQLTOP_CONFIG",
		Flags: func(f *pflag.FlagSet) {
			flags = f
			f.BoolVar(&cli.expand, "expand", false, "also monitor every streaming standby of the given servers")
			f.StringVarP(&cli.user, "user", "U", "", "user name (overrides the address / config)")
			f.StringVarP(&password, "password", "P", "", "password (overrides everything else; prefer PGPASSWORD or ~/.pgpass)")
			f.StringVarP(&cli.port, "port", "p", "", "port (overrides the address)")
			f.StringVarP(&cli.dbname, "dbname", "d", "", "database to connect to (default postgres; I, P and V modes show this database)")
			f.StringVar(&cli.sslmode, "sslmode", "", "libpq sslmode: "+strings.Join(sslModes, ", "))
		},
		Load: func(path string) (*core.Loaded, error) {
			var err error
			if cli.sslmode, err = parseSSLMode(cli.sslmode); err != nil {
				return nil, fmt.Errorf("--%w", err)
			}
			for _, p := range strings.Split(cli.port, ",") {
				if cli.port != "" && !digitsRe.MatchString(p) {
					return nil, errors.New("--port must be a number")
				}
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
					pw := core.NewPasswordSource(ctx, AppName, defaultUser)
					targets, err := resolve(names, groups, cfg, cli, pw)
					if err != nil {
						return nil, err
					}
					return openTargets(ctx, targets, pw), nil
				}}, nil
		},
	}, args)
}
