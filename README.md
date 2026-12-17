# dbtop (Go)

Python으로 작성된 innotop 스타일 모니터(postgresqltop, mssqltop, mysqltop, mongodbtop)의 Go 버전입니다.
실행 파일 하나로 배포되며 Python, libpq, ODBC 드라이버가 필요 없습니다.

| 도구 | 상태 |
|---|---|
| postgresqltop | 이식 완료 |
| mssqltop | 이식 완료 |
| mysqltop | 이식 완료 |
| mongodbtop | 이식 완료 (실서버 검증은 아직) |

화면, 키, 명령행 옵션, 설정 파일(`~/.postgresqltop.ini`, `~/.mssqltop.ini`, `~/.mysqltop.ini`, `~/.mongodbtop.ini`), batch 출력은 Python판과 같습니다.
사용법은 Python판 README([postgresqltop](https://github.com/bylee5/postgresqltop), [mssqltop](https://github.com/bylee5/mssqltop), [mysqltop](https://github.com/bylee5/mysqltop), [mongodbtop](https://github.com/bylee5/mongodbtop))와 `--help`를 보세요.

## 설치

[Releases](https://github.com/bylee5/dbtop/releases)에서 받으세요.

| OS | 방법 |
|---|---|
| Windows x64 | `mysqltop-0.2.0-x64.msi` 실행. 조용히 설치하려면 관리자 터미널에서 `msiexec /i mysqltop-0.2.0-x64.msi /qn` |
| Linux (RPM 계열) | `sudo dnf install ./mysqltop-0.2.0-1.x86_64.rpm` (ARM은 `aarch64`) |
| macOS, 그 밖의 Linux | `dbtop-0.2.0-<OS>-<CPU>.tar.gz`를 풀고 필요한 도구를 `/usr/local/bin`에 복사. Apple Silicon은 `darwin-arm64`, Intel 맥은 `darwin-amd64` |

- 네 도구 모두 방법이 같고, 필요한 패키지가 없습니다. Python판 MSI / RPM 위에 설치하면 그것을 대체합니다. 설정 파일(`~/.mysqltop.ini` 등)은 그대로 씁니다.
- pip이나 `install.ps1` / `install.sh`로 설치한 Python판은 대체되지 않습니다. PATH에서 먼저 나오는 쪽이 실행되므로 먼저 제거하세요.
- 코드 서명이 없어 Windows SmartScreen, macOS Gatekeeper 경고가 나올 수 있습니다. macOS에서는 `xattr -d com.apple.quarantine 파일`로 풉니다.

설치 파일 만들기 (Windows, PowerShell 7, .NET 6 이상 런타임. Docker는 필요 없습니다). 결과는 `dist/`:

```
./packaging/build.ps1 -Version 0.2.0
```

설치 파일에는 실행 파일에 들어간 모듈의 라이선스 전문(`THIRD_PARTY_LICENSES`)이 함께 들어갑니다. `bin/`의 파일만 따로 배포할 때도 함께 주세요.

## 빌드와 테스트

```
go build -o bin/ ./cmd/...               # 현재 OS용
./build.ps1                              # Windows / Linux / macOS용 전부 (PowerShell 7)
go test ./...
```

실서버 테스트는 접속 주소를 주면 실행됩니다. 테이블을 만들고 세션을 종료하므로 테스트 서버에만 쓰세요.

```
POSTGRESQLTOP_TEST_DSN="postgresql://postgres:pw@localhost:5432/postgres" go test ./internal/pg -run Live
MSSQLTOP_TEST_SERVER="localhost,1433" MSSQLTOP_TEST_USER=sa MSSQLTOP_TEST_PASSWORD=pw go test ./internal/mssql -run Live
MYSQLTOP_TEST_SERVER="mysql://root:pw@127.0.0.1:3306" go test ./internal/mysql -run Live
MONGODBTOP_TEST_URI="mongodb://root:pw@127.0.0.1:27017" go test ./internal/mongo -run Live -v    # 읽기만 합니다
```

mssql 테스트는 사용자 이름이 없으면 Windows 인증을 씁니다.

`internal/*/testdata/*.json`은 실서버의 응답(mssql, mysql, mongo는 합성 데이터)과 Python판이 그 응답으로 만든 화면을 기록한 것입니다.
`golden_test.go`가 Go판의 표, 헤더, 화면, 상세 텍스트가 같은지 비교합니다. 다시 만들려면 Python판 저장소를
이 폴더 옆에 clone한 뒤 실행하세요 (`psycopg[binary]`, Windows에서는 `windows-curses`도 필요):

```
python tools/pg_golden.py pg16 HOST PORT USER PASSWORD
python tools/mssql_golden.py synthetic
python tools/mssql_golden.py OUT.json SERVER [USER PASSWORD]     # 실서버 기록 (pyodbc 필요)
python tools/mysql_golden.py synthetic
python tools/mysql_golden.py OUT.json HOST PORT USER PASSWORD    # 실서버 기록 (PyMySQL 필요)
python tools/mongo_golden.py synthetic                           # pymongo 필요
python tools/mongo_golden.py OUT.json URI                        # 실서버 기록
```

실서버 기록에는 호스트 이름과 실행된 SQL이 들어가므로 저장소에 넣지 말고
`MSSQLTOP_GOLDEN=OUT.json go test ./internal/mssql -run Golden`
(mysql은 `MYSQLTOP_GOLDEN`, `./internal/mysql`, mongo는 `MONGODBTOP_GOLDEN`, `./internal/mongo`)으로 비교하세요.

## 구조

- `internal/grid` — 값 포맷, 범용 테이블, TSV
- `internal/core` — 키 처리, 화면 렌더링, 서버별 수집 고루틴, batch, INI, 비밀번호. 모든 도구가 함께 씁니다
- `internal/sqlconn` — database/sql 드라이버로 여러 결과 집합을 읽는 연결 (mssql, mysql)
- `internal/pg`, `internal/mssql`, `internal/mysql`, `internal/mongo` — DB별 부분: SQL(`sql/*.sql`), 수집, 화면 정의, 설정, CLI

새 도구는 `core.Spec`, `core.Server`, `core.Collector`를 구현하면 됩니다.

## Python판과 다른 점

공통

- 서버가 응답하지 않으면(네트워크 단절) 20초 뒤 클라이언트가 연결을 끊고 다시 접속합니다.
- 긴 옵션은 줄여 쓸 수 없습니다 (`--int` → `--interval`).
- W 모드에서 값이 같은 행은 항상 이름순입니다.
- 접속 오류 문구가 다릅니다.

postgresqltop

- 접속에 libpq 대신 pgx를 씁니다. Kerberos / SSPI(GSSAPI) 인증은 지원하지 않습니다.
- `params`의 `sslcrl`, `sslcrldir`, `requirepeer`, `hostaddr`, `gssencmode=require`는 오류가 납니다.
  `keepalives*`, `tcp_user_timeout`, `sslcompression`, `load_balance_hosts` 등은 무시합니다.
- 데이터베이스 인코딩과 관계없이 UTF-8로 받습니다.

mssqltop

- 접속에 ODBC 대신 go-mssqldb를 씁니다. `driver` 설정과 `--driver`는 받기만 하고 무시합니다.
- 암호화 기본값은 항상 ODBC Driver 18과 같은 `mandatory`입니다. 인증서를 검사하므로 자체 서명 인증서에는
  `--trust-cert`가 필요합니다. Driver 17을 쓰던 환경은 암호화하지 않는 것이 기본이었습니다.
- `options`에는 다음 ODBC 속성을 쓸 수 있습니다: `APP`, `Server`, `Database`, `UID`, `Trusted_Connection`, `Encrypt`,
  `TrustServerCertificate`, `ApplicationIntent`, `MultiSubnetFailover`, `WSID`, `HostNameInCertificate`, `ServerCertificate`,
  `ServerSPN`, `Failover_Partner`, `FailoverPartnerSPN`, `KeepAlive`. `Language`, `MARS_Connection`처럼 결과에 영향이 없는
  속성은 무시하고, 그 밖의 속성(`Authentication` 등)은 오류가 납니다. Microsoft Entra ID 인증은 지원하지 않습니다.
- 로컬 서버는 공유 메모리, TCP 순으로 접속합니다. 명명된 파이프는 `np:` 주소일 때만 씁니다.
- Linux / macOS의 Windows 인증은 파일로 된 Kerberos 티켓 캐시(`kinit`)를 씁니다.

mysqltop

- 접속에 PyMySQL 대신 go-sql-driver/mysql을 씁니다. `caching_sha2_password`에 별도 패키지가 필요 없습니다.
- my.cnf에서는 `user`와 `password`만 읽습니다 (PyMySQL은 `--defaults-file`의 `host`, `ssl-ca` 등도 읽었습니다). `!include`는 따라가지 않습니다.
- PAM / LDAP처럼 비밀번호를 그대로 보내는 인증은 `ssl_mode`가 `REQUIRED` 이상일 때만 됩니다.
- D 모드: 호스트 이름이 확인되는 클라이언트에서 User 열에 IP가 나오던 문제를 고쳤습니다.
  이 때문에 그런 실서버 기록은 골든 비교에서 교착 화면이 다르게 나옵니다.
- 권한·구문 오류뿐 아니라 서버가 돌려준 모든 SQL 오류에서 연결을 유지합니다 (서버 종료, KILL 등은 다시 접속).

mongodbtop

- 접속에 pymongo 대신 공식 Go 드라이버(v2)를 씁니다. `mongodb+srv://` 주소에 별도 패키지가 필요 없습니다.
- Kerberos(`authMechanism=GSSAPI`) 인증은 지원하지 않습니다.
- 주소 형식 오류의 종료 코드는 1이 아니라 2입니다.
- 접속에 실패하면 "server selection timed out" 대신 실제 원인(연결 거부 등)을 보여 줍니다.
