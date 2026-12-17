package mongo

import (
	"context"
	"fmt"
	"strings"

	"dbtop/internal/core"

	"github.com/spf13/pflag"
)

// Version은 빌드할 때 -ldflags "-X dbtop/internal/mongo.Version=…"로 바꿀 수 있다.
var Version = "0.3.0"

const usageHead = `usage: mongodbtop [options] [TARGET ...]

innotop-style real-time monitor for MongoDB

  TARGET  MongoDB URI, or server / group name from the config file
          [default: config 'default', env MONGODB_URI, or mongodb://localhost:27017]

options:
`

const usageTail = `
MODES: Q queries, T transactions, L lock waits, C commands, S status over time,
       B WiredTiger cache, R replication, O collection activity (top), D database sizes,
       A all servers (one summary row per server)

SERVERS: a target is a URI, or a server / group name from the config file
  (~/.mongodbtop.ini, or --config / MONGODBTOP_CONFIG). See --list.

PASSWORDS are never read from the config file. Lookup order:
  -p, password_env, MONGODBTOP_PASSWORD_<NAME>, MONGODB_PASSWORD, keyring, prompt

EXAMPLES:
  mongodbtop
  mongodbtop prod-rs                                      (name from the config file)
  mongodbtop -g prod                                      (every server in group prod)
  mongodbtop mongodb://db1:27017/?replicaSet=rs0 --expand (one entry per member)
  mongodbtop mongodb://db1:27017 mongodb://db2:27017      (press n / w to switch)
  mongodbtop -b -m S -c 10 -i 1                           (vmstat-like batch output)
  mongodbtop -b -m A -g prod -c 0 -i 10                   (all servers, every 10s)
`

// friendlyError는 흔한 접속 실패를 짧고 조치 가능한 메시지로 바꾼다.
func friendlyError(server string, err error) string {
	msg, code := shortErr(err), int32(0)
	if e := commandError(err); e != nil {
		msg, code = e.Message, e.Code
	}
	switch {
	case code == 13 && strings.Contains(msg, "requires authentication"):
		return server + " requires authentication — pass credentials, e.g.\n" +
			"  mongodbtop \"mongodb://USER:PASSWORD@HOST:27017/?authSource=admin\"\n" +
			"  mongodbtop mongodb://HOST:27017 -u USER -p PASSWORD --auth-db admin\n" +
			"  or set user / password_env for the server in ~/.mongodbtop.ini"
	case code == 13:
		return fmt.Sprintf("%s: not authorized (%s). The user needs the clusterMonitor role (plus killop to kill operations).", server, msg)
	case code == 18 || strings.Contains(msg, "Authentication failed") || strings.Contains(msg, "auth error"):
		return fmt.Sprintf("%s: authentication failed (%s). Check user/password and the auth database (--auth-db / authSource, usually admin).",
			server, msg)
	}
	if s := selectionError(err); s != "" {
		return fmt.Sprintf("%s: cannot connect (%s). Check host/port, firewall and whether TLS is required (tls=true in the URI).", server, s)
	}
	return fmt.Sprintf("cannot run serverStatus on %s: %s", server, msg)
}

// openTargets는 접속 대상마다 수집기를 만들고, expand 대상은 레플리카셋 멤버로 펼친다.
// 멤버 탐색에 실패하면 경고하고 시드만 쓴다 (나중에 살아나면 화면에서 보인다).
func openTargets(ctx context.Context, targets []target) []core.Opened {
	lists := make([][]core.Opened, len(targets))
	warnings := make([]string, len(targets))
	core.Parallel(len(targets), func(i int) {
		t, seed := targets[i], NewCollector(targets[i].opts)
		lists[i] = []core.Opened{{Name: t.label, C: seed}}
		if !t.expand {
			return
		}
		hosts, opts, err := seed.members(ctx)
		if err != nil {
			warnings[i] = fmt.Sprintf("%s: cannot list replica set members (%s); monitoring the seed only", t.label, shortErr(err))
			return
		}
		if len(hosts) == 0 { // 레플리카셋이 아니다
			return
		}
		seed.Close()
		lists[i] = nil
		for j, h := range hosts {
			lists[i] = append(lists[i], core.Opened{Name: t.label + "/" + h, C: NewCollector(opts[j])})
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
		ConfigHelp: "default ~/.mongodbtop.ini or env MONGODBTOP_CONFIG",
		Flags: func(f *pflag.FlagSet) {
			flags = f
			f.BoolVar(&cli.expand, "expand", false, "monitor every replica set member separately")
			f.StringVarP(&cli.user, "username", "u", "", "user name (overrides the URI / config)")
			f.StringVarP(&password, "password", "p", "", "password (overrides everything else)")
			f.StringVar(&cli.authDB, "auth-db", "", "authentication database")
			f.BoolVar(&cli.noDirect, "no-direct", false, "do not force a direct connection for single-host URIs")
		},
		Load: func(path string) (*core.Loaded, error) {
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
