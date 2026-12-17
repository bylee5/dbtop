# dbtop

터미널에서 데이터베이스를 실시간으로 살펴보는 [innotop](https://github.com/innotop/innotop) 스타일 모니터 모음입니다.
실행 중인 쿼리, 트랜잭션, 락 대기, 복제 지연 등을 보고 문제 세션을 바로 종료할 수 있습니다.

실행 파일 하나로 동작하며 DB 클라이언트나 런타임을 따로 설치할 필요가 없습니다.

| 도구 | 대상 |
|---|---|
| `postgresqltop` | PostgreSQL 10 이상 |
| `mssqltop` | Microsoft SQL Server |
| `mysqltop` | MySQL, MariaDB |
| `mongodbtop` | MongoDB |
| `oracletop` | Oracle Database 19c 이상 (CDB / PDB) |

Linux에서 PostgreSQL 17, SQL Server 2022, MySQL 8.4, MariaDB 11.4, MongoDB 4.4와 8.0(레플리카셋),
Oracle 18c XE와 23ai Free로 시험했습니다.

## 설치

[Releases](https://github.com/bylee5/dbtop/releases)에서 받으세요. 모든 도구의 설치 방법이 같습니다.

| OS | 방법 |
|---|---|
| Windows x64 | `mysqltop-0.3.0-x64.msi` 실행. 조용히 설치하려면 관리자 터미널에서 `msiexec /i mysqltop-0.3.0-x64.msi /qn` |
| Linux (RPM 계열) | `sudo dnf install ./mysqltop-0.3.0-1.x86_64.rpm` (ARM은 `aarch64`) |
| macOS, 그 밖의 Linux | `dbtop-0.3.0-<OS>-<CPU>.tar.gz`를 풀고 필요한 도구를 `/usr/local/bin`에 복사 |

macOS는 Apple Silicon이면 `darwin-arm64`, Intel이면 `darwin-amd64`를 받으세요.

```sh
tar xzf dbtop-0.3.0-darwin-arm64.tar.gz
sudo mkdir -p /usr/local/bin
sudo cp dbtop-0.3.0/mysqltop /usr/local/bin/
mysqltop --version
```

코드 서명이 없어 Windows SmartScreen이나 macOS Gatekeeper 경고가 나올 수 있습니다.
macOS에서는 `sudo xattr -d com.apple.quarantine /usr/local/bin/mysqltop`으로 풉니다.

## 빠른 시작

```sh
postgresqltop monitor@db1:5432/postgres
mssqltop monitor@db1,1433 --trust-cert
mysqltop monitor@db1:3306
mongodbtop "mongodb://monitor@db1:27017/?authSource=admin"
oracletop c##monitor@db1:1521/ORCLCDB
```

비밀번호는 실행할 때 물어봅니다. 서버를 여러 대 주면 전체 요약 화면(`A`)으로 시작합니다.
주소 형식과 전체 옵션은 `--help`에 있습니다.

모니터링 계정에 필요한 권한은 다음과 같습니다. 세션을 종료하려면 DB별 종료 권한이 따로 필요합니다.

| 도구 | 조회 권한 |
|---|---|
| postgresqltop | `pg_monitor` 역할 |
| mssqltop | `VIEW SERVER STATE` |
| mysqltop | `PROCESS`, `REPLICATION CLIENT`, `performance_schema`의 `SELECT` |
| mongodbtop | `clusterMonitor` 역할 (종료는 `killop`) |
| oracletop | `CREATE SESSION`, `SELECT_CATALOG_ROLE` (종료는 `ALTER SYSTEM`) |

## 화면

대문자 키로 화면을 바꿉니다. `-m`으로 시작 화면을 고를 수 있습니다.

| 키 | postgresqltop | mssqltop | mysqltop | mongodbtop | oracletop |
|---|---|---|---|---|---|
| `Q` | 실행 중인 쿼리 | 실행 중인 요청 | 프로세스 목록 | 실행 중인 작업 | 활성 세션 |
| `T` | 트랜잭션 | 트랜잭션 | InnoDB 트랜잭션 | 트랜잭션 | 트랜잭션, undo |
| `L` | 블로킹, 락 대기 | 블로킹, 락 대기 | 락 대기 (행, 메타데이터) | 락 대기 | 블로킹 (RAC 전체) |
| `W` | 대기 이벤트 | 대기 통계 | 대기 이벤트 | | 대기 이벤트 |
| `S` | 시간별 상태 | 시간별 상태 | 시간별 상태 | 시간별 상태 | 시간별 상태 |
| `B` | 버퍼, 체크포인트, WAL | 메모리, 버퍼 풀 | InnoDB 버퍼 | WiredTiger 캐시 | SGA, PGA, redo, undo |
| `R` | 복제 | Always On | 복제 | 복제 | Data Guard |
| `I` | 테이블 I/O | 파일 I/O | 파일 I/O | | 파일 I/O |
| `P` | 상위 쿼리 (`pg_stat_statements`) | 상위 쿼리 (플랜 캐시) | 상위 쿼리 (다이제스트) | | 상위 SQL (커서 캐시) |
| `D` | 데이터베이스 | 데이터베이스 | 최근 교착 상태 | 데이터베이스 크기 | 테이블스페이스, TEMP, FRA |
| `C` | | | 명령별 처리량 | 명령별 처리량 | |
| `O` | | | 스키마 크기 | 컬렉션별 활동 | |
| `U` | | | 사용자별 연결 | | |
| `V` | Vacuum, XID wraparound | | | | |
| `A` | 전체 서버 | 전체 서버 | 전체 서버 | 전체 서버 | 전체 서버 |

## 키

| 키 | 동작 |
|---|---|
| `↑` `↓` `PgUp` `PgDn` | 행 선택 |
| `Enter`, `e` | 선택한 행의 상세 (전체 쿼리 등). `A` 화면에서는 서버 열기 |
| `k` | 선택한 세션 종료 (확인 후 실행) |
| `x` | postgresqltop, mysqltop, oracletop: 쿼리만 취소하고 연결은 유지. 그 밖에는 `k`와 같음 |
| `f`, `/` | 문자열로 거르기, `c`로 해제 |
| `<` `>` `←` `→`, `r` | 정렬 열 변경, 순서 뒤집기 |
| `i` | 유휴 세션과 비활성 행 표시 |
| `s`, `p`, `Space` | 갱신 주기 변경, 일시 정지, 바로 갱신 |
| `n`, `N`, `w` | 다음 서버, 이전 서버, 서버 고르기 |
| `?`, `q` | 도움말, 종료 |

## 서버 목록

자주 쓰는 서버를 홈 폴더의 설정 파일(`~/.postgresqltop.ini`, `~/.mssqltop.ini`, `~/.mysqltop.ini`, `~/.mongodbtop.ini`,
`~/.oracletop.ini`)에 적어 두면 이름이나 그룹으로 접속할 수 있습니다.

```ini
; ~/.mysqltop.ini
[defaults]
interval = 2
user = monitor
default = prod            ; 인자 없이 실행했을 때 접속할 서버 또는 그룹

[server:prod-db1]
server = db1.example.com:3306
groups = prod
expand = yes              ; 복제본도 함께 모니터링

[server:prod-db2]
server = db2.example.com
groups = prod
password_env = DB2_PW     ; 비밀번호를 읽을 환경변수
```

mongodbtop은 `server` 대신 `uri = mongodb://…`를 씁니다. 도구별 전체 예시는 [packaging/ini](packaging/ini)에 있습니다.

```sh
mysqltop --list           # 서버 목록
mysqltop prod-db1         # 이름으로 접속
mysqltop -g prod          # 그룹 전체
```

`--expand`(설정 파일은 `expand`)는 스탠바이, 가용성 그룹 복제본, 레플리카셋 멤버, RAC 인스턴스처럼 연결된 서버까지 펼쳐서 보여 줍니다.

### 비밀번호

설정 파일의 `password` 키는 지원하지 않습니다. 다음 방법을 쓰세요. 자세한 순서는 도구별 `--help`에 있습니다.

- `password_env`로 지정한 환경변수, 또는 `<도구>_PASSWORD_<서버 이름>` (예: `MYSQLTOP_PASSWORD_PROD_DB1`)
- OS 키체인 (Windows 자격 증명 관리자, macOS Keychain, Linux Secret Service)
- DB별 표준 방법 (`PGPASSWORD`, `~/.pgpass`, `MYSQL_PWD`, `~/.my.cnf`, `MSSQL_PASSWORD`, `MONGODB_PASSWORD`, `ORACLE_PASSWORD`)
- 실행할 때 직접 입력

## Batch 출력

`-b`를 주면 화면 대신 탭으로 구분한 텍스트를 출력합니다.

```sh
mysqltop -b -m S -c 10 -i 1 db1          # 1초 간격으로 10번
mysqltop -b -m A -g prod -c 0 -i 10      # 그룹 전체를 10초마다 계속
```

## 알아둘 점

공통

- 서버가 20초 동안 응답하지 않으면 연결을 끊고 다시 접속합니다.

postgresqltop

- Kerberos / SSPI(GSSAPI) 인증은 지원하지 않습니다.
- `params`의 `sslcrl`, `sslcrldir`, `requirepeer`, `hostaddr`, `gssencmode=require`는 오류가 납니다.
  `keepalives*`, `tcp_user_timeout`, `sslcompression`, `load_balance_hosts` 등은 무시합니다.

mssqltop

- 사용자 이름이 없으면 Windows 인증을 씁니다. Linux / macOS에서는 파일로 된 Kerberos 티켓 캐시(`kinit`)를 씁니다.
- 기본으로 암호화하고 인증서를 검사합니다. 자체 서명 인증서에는 `--trust-cert`가 필요합니다.
- 로컬 서버는 공유 메모리, TCP 순으로 접속합니다. 명명된 파이프는 `np:` 주소일 때만 씁니다.
- `options`에는 다음 ODBC 속성을 쓸 수 있습니다: `APP`, `Server`, `Database`, `UID`, `Trusted_Connection`, `Encrypt`,
  `TrustServerCertificate`, `ApplicationIntent`, `MultiSubnetFailover`, `WSID`, `HostNameInCertificate`, `ServerCertificate`,
  `ServerSPN`, `Failover_Partner`, `FailoverPartnerSPN`, `KeepAlive`. 결과에 영향이 없는 속성은 무시하고,
  그 밖의 속성(`Authentication` 등)은 오류가 납니다. Microsoft Entra ID 인증은 지원하지 않습니다.

mysqltop

- my.cnf에서는 `[client]`의 `user`와 `password`만 읽고, `!include`는 따라가지 않습니다.
- MariaDB는 메타데이터 락 계측이 기본으로 꺼져 있어 `L` 화면에 블로커가 나오지 않습니다. 보려면 서버 설정에
  `performance_schema=ON`과 `performance-schema-instrument='wait/lock/metadata/sql/mdl=ON'`을 추가하세요.
- PAM / LDAP처럼 비밀번호를 그대로 보내는 인증은 `ssl_mode`가 `REQUIRED` 이상일 때만 됩니다.

mongodbtop

- `replicaSet`이 없는 단일 호스트 주소는 그 노드에 직접 접속합니다. 끄려면 `--no-direct`를 쓰세요.
- Kerberos(`authMechanism=GSSAPI`) 인증은 지원하지 않습니다.

oracletop

- Diagnostics Pack과 Tuning Pack이 필요한 뷰(ASH, AWR, SQL Monitor)는 조회하지 않습니다.
- CDB 루트에 공통 사용자(`c##…`)로 접속하면 모든 PDB가, PDB에 접속하면 그 PDB만 보입니다. 계정을 만드는 SQL은
  [oracletop.ini.example](packaging/ini/oracletop.ini.example)에 있습니다. `CONTAINER_DATA`를 주지 않으면 루트의 세션만 보입니다.
- `tnsnames.ora`는 읽지 않습니다. `host:port/service` 또는 `host:port:SID`로 접속하세요.
- `options`에는 `SSL`, `SSL VERIFY`, `WALLET`(TCPS), `ENCRYPTION`, `DATA INTEGRITY`(네이티브 암호화), `PROXY CLIENT NAME` 등을 쓸 수 있습니다.
- RAC(`--expand`), Data Guard, TCPS와 월렛, OS 인증은 실제 환경에서 시험하지 못했습니다.

## 개발

```sh
go build -o bin/ ./cmd/...               # 현재 OS용
go test ./...
./build.ps1                              # Windows / Linux / macOS용 전부 (PowerShell 7)
./packaging/build.ps1 -Version 0.3.0     # MSI, RPM, tar.gz → dist/ (Windows, .NET 6 이상 런타임)
```

`golden_test.go`는 `testdata`에 기록해 둔 서버 응답으로 표와 화면을 만들어 기대한 결과와 같은지 비교합니다.

실서버 테스트는 접속 주소를 주면 실행됩니다. 테이블을 만들고 세션을 종료하므로 테스트 서버에만 쓰세요.

```sh
POSTGRESQLTOP_TEST_DSN="postgresql://postgres:pw@localhost:5432/postgres" go test ./internal/pg -run Live
MSSQLTOP_TEST_SERVER="localhost,1433" MSSQLTOP_TEST_USER=sa MSSQLTOP_TEST_PASSWORD=pw go test ./internal/mssql -run Live
MYSQLTOP_TEST_SERVER="mysql://root:pw@127.0.0.1:3306" go test ./internal/mysql -run Live
MONGODBTOP_TEST_URI="mongodb://root:pw@127.0.0.1:27017" go test ./internal/mongo -run LiveAll -v        # 읽기만
MONGODBTOP_TEST_WRITE_URI="mongodb://127.0.0.1:27017" go test ./internal/mongo -run LiveKill -v   # 레플리카셋 프라이머리
ORACLETOP_TEST_SERVER="oracle://system:pw@localhost:1521/FREE" go test ./internal/oracle -run Live
```

| 폴더 | 내용 |
|---|---|
| `internal/grid` | 값 포맷, 범용 테이블, TSV |
| `internal/core` | 키 처리, 화면 렌더링, 서버별 수집, batch, 설정 파일, 비밀번호 (모든 도구 공용) |
| `internal/sqlconn` | 여러 결과 집합을 읽는 database/sql 연결 (mssql, mysql, oracle) |
| `internal/pg`, `mssql`, `mysql`, `mongo`, `oracle` | DB별 SQL, 수집, 화면 정의, 설정, CLI |

새 도구는 `core.Spec`, `core.Server`, `core.Collector`를 구현하면 됩니다.

## 라이선스

[MIT](LICENSE). 설치 파일에는 실행 파일에 포함된 오픈소스의 라이선스 전문(`THIRD_PARTY_LICENSES`)이 들어 있습니다.
실행 파일만 따로 배포할 때도 함께 주세요.
