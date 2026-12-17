package mysql

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"strings"

	"dbtop/internal/core"

	"github.com/spf13/pflag"
)

// Version은 빌드할 때 -ldflags "-X dbtop/internal/mysql.Version=…"로 바꿀 수 있다.
var Version = "0.3.0"

const usageHead = `usage: mysqltop [options] [TARGET ...]

innotop-style real-time monitor for MySQL and MariaDB

  TARGET  server address, or server / group name from the config file
          [default: config 'default', env MYSQL_HOST, or localhost]

options:
`

const usageTail = `
MODES: Q query list, T InnoDB transactions, L lock waits (row + metadata),
       D latest deadlock, C command summary, W wait events, S status over time,
       B InnoDB buffers, I file I/O, R replication, P top queries (digest),
       O schemas, U users, A all servers

SERVERS: a target is a server address, or a server / group name from the config file
  (~/.mysqltop.ini, or --config / MYSQLTOP_CONFIG). See --list.
  address:  [user@]host[:port]   |   [user@]/path/to/mysqld.sock
            mysql://[user[:password]@]host[:port][/database][?ssl-mode=REQUIRED&ssl-ca=PATH]
  Without a user name, the config / my.cnf user or your OS login name is used (like mysql).

PASSWORDS are never read from the config file. Lookup order:
  -p, password_env, MYSQLTOP_PASSWORD_<NAME>, MYSQL_PWD, keyring, my.cnf [client], prompt

EXAMPLES:
  mysqltop                                    (MYSQL_HOST or localhost)
  mysqltop -u monitor db1                     (password from env / my.cnf / prompt)
  mysqltop monitor@db1:3307
  mysqltop root@/var/run/mysqld/mysqld.sock
  mysqltop prod-db1                           (name from the config file)
  mysqltop -g prod                            (every server in group prod)
  mysqltop db1 --expand                       (also its replicas / Group Replication members)
  mysqltop db1 db2 db3                        (press n / w to switch, A for overview)
  mysqltop -b -m S -c 10 -i 1                 (vmstat-like batch output)
  mysqltop -b -m A -g prod -c 0 -i 10         (all servers, every 10s)
`

var errorCodeRe = regexp.MustCompile(`\((\d{4})\)`)

// friendlyError는 흔한 접속 실패를 짧고 조치 가능한 메시지로 바꾼다.
func friendlyError(server string, err error) string {
	msg := err.Error()
	low := strings.ToLower(msg)
	code := ""
	if m := errorCodeRe.FindStringSubmatch(msg); m != nil {
		code = m[1]
	}
	switch code {
	case "1045", "1698":
		return fmt.Sprintf("%s: access denied (%s).\n"+
			"  Check the user / password:\n"+
			"    mysqltop -u USER HOST            (password from MYSQL_PWD, ~/.my.cnf or the prompt)\n"+
			"    or set user / password_env for the server in ~/.mysqltop.ini", server, msg)
	case "1130":
		return fmt.Sprintf("%s: this client host is not allowed (%s).\n"+
			"  Create the account for your client address, e.g. CREATE USER 'monitor'@'10.%%' …", server, msg)
	case "1227", "1142":
		return fmt.Sprintf("%s: not authorized (%s).\n"+
			"  The monitoring user needs PROCESS, REPLICATION CLIENT and SELECT on performance_schema.", server, msg)
	case "":
		switch {
		case strings.Contains(low, "cleartext password"): // 메시지만으로 충분하다
			return server + ": " + msg
		case strings.Contains(low, "tls"), strings.Contains(low, "certificate"):
			return fmt.Sprintf("%s: TLS problem (%s).\n"+
				"  For self-signed certificates use --ssl-mode REQUIRED (no verification) or give --ssl-ca;\n"+
				"  --ssl-mode DISABLED turns TLS off.", server, msg)
		case strings.Contains(low, "cannot connect"):
			return fmt.Sprintf("%s: cannot connect (%s).\n"+
				"  Check host / port (-P) / socket (-S), firewall and that mysqld listens on that address\n"+
				"  (bind_address, skip_networking).", server, msg)
		}
	}
	return fmt.Sprintf("cannot query %s: %s", server, msg)
}

// openTargets는 접속 대상마다 수집기를 만들고, expand 대상은 복제 토폴로지로 펼친다.
// 토폴로지 탐색에 실패하면 경고하고 시드 서버만 쓴다.
func openTargets(ctx context.Context, targets []target) []core.Opened {
	lists := make([][]core.Opened, len(targets))
	warnings := make([]string, len(targets))
	core.Parallel(len(targets), func(i int) {
		t, seed := targets[i], NewCollector(targets[i].opts)
		lists[i] = []core.Opened{{Name: t.label, C: seed}}
		if !t.expand {
			return
		}
		nodes, group, err := seed.topology(ctx)
		if err != nil {
			warnings[i] = fmt.Sprintf("%s: cannot discover the replication topology (%v); monitoring the seed only", t.label, err)
			return
		}
		if len(nodes) == 0 {
			warnings[i] = t.label + ": no Group Replication members or registered replicas found " +
				"(replicas need report_host); monitoring it directly"
			return
		}
		if group { // 멤버 목록에는 시드도 들어 있다
			seed.Close()
			lists[i] = nil
		}
		for _, n := range nodes {
			o := t.opts
			o.Host, o.Port, o.Socket = n.Host, cmp.Or(int(n.Port), defaultPort), ""
			lists[i] = append(lists[i], core.Opened{Name: fmt.Sprintf("%s/%s:%d", t.label, o.Host, o.Port), C: NewCollector(o)})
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
		ConfigHelp: "default ~/.mysqltop.ini or env MYSQLTOP_CONFIG",
		Flags: func(f *pflag.FlagSet) {
			flags = f
			f.BoolVar(&cli.expand, "expand", false, "also monitor the replication topology (Group Replication members, or replicas from SHOW REPLICAS)")
			f.StringVarP(&cli.user, "user", "u", "", "MySQL user (overrides the address / config)")
			f.StringVarP(&password, "password", "p", "", "password (overrides everything else; prefer MYSQL_PWD or the prompt)")
			f.BoolVar(&cli.askPassword, "ask-pass", false, "always prompt for the password")
			f.IntVarP(&cli.port, "port", "P", 0, "TCP port (default 3306, or MYSQL_TCP_PORT)")
			f.StringVarP(&cli.socket, "socket", "S", "", "unix socket file")
			f.StringVarP(&cli.database, "database", "D", "", "default database (not needed for monitoring)")
			f.StringVar(&cli.tls.mode, "ssl-mode", "", strings.Join(sslModes, ", ")+" (default PREFERRED)")
			f.StringVar(&cli.tls.ca, "ssl-ca", "", "CA certificate file (PEM)")
			f.StringVar(&cli.tls.cert, "ssl-cert", "", "client certificate file (PEM)")
			f.StringVar(&cli.tls.key, "ssl-key", "", "client private key file (PEM)")
			f.StringVar(&cli.defaultsFile, "defaults-file", "", "my.cnf to read [client] user / password from (default ~/.my.cnf)")
		},
		Load: func(path string) (*core.Loaded, error) {
			var err error
			if cli.tls.mode, err = parseSSLMode(cli.tls.mode); err != nil {
				return nil, fmt.Errorf("--ssl-mode: %w", err)
			}
			if flags.Changed("port") && (cli.port <= 0 || cli.port > 65535) {
				return nil, fmt.Errorf("--port must be between 1 and 65535")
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
					pw := core.NewPasswordSource(ctx, AppName, core.OSUser)
					targets, err := resolve(names, groups, cfg, cli, pw)
					if err != nil || ctx.Err() != nil {
						return nil, err
					}
					return openTargets(ctx, targets), nil
				}}, nil
		},
	}, args)
}
