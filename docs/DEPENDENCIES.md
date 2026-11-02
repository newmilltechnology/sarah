# Dependency register

Every dependency, why it could not be avoided, who maintains it, and whether it touches PHI. Versions are copied exactly from `go.mod` (Go modules) or from the work order (platform components). Maintainer is written only as the module path shows it, or "to check".

## Platform components

| Name | Exact version | Why it could not be avoided | Maintainer | Touches PHI |
|---|---|---|---|---|
| Go | 1.27.3 | The implementation language; builds and tests the whole platform | the Go project | no |
| PostgreSQL | 18.6 | The only database; stores all clinic records | to check | yes |
| Wails | v3.0.0 | The desktop client framework for the one packaged client | to check | yes |
| Node | 26.13.0 | Client build only (frontend assets) | to check | no |
| npm | 11.20.0 | Client build only (frontend assets) | to check | no |
| WebView2 | to check | Windows client runtime that hosts the desktop client UI | to check | yes |

## Go modules (exact versions from go.mod)

| Name | Exact version | Why it could not be avoided | Maintainer | Touches PHI |
|---|---|---|---|---|
| github.com/jackc/pgx/v5 | v5.12.0 | PostgreSQL driver; the only outside database access path | jackc (github.com/jackc) | yes |
| golang.org/x/crypto | v0.58.0 | Password hashing, TOTP and other crypto primitives; repo rule: never write your own cipher or hash | the Go project | yes |
| golang.org/x/term | v0.47.0 | Reading secrets (for example passwords) from the terminal without echo | the Go project | yes |
| github.com/jackc/pgpassfile | v1.0.0 | Indirect: pulled in by pgx/v5 for PostgreSQL password file support | jackc (github.com/jackc) | yes |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | Indirect: pulled in by pgx/v5 for PostgreSQL connection service file support | jackc (github.com/jackc) | yes |
| github.com/jackc/puddle/v2 | v2.2.3 | Indirect: pulled in by pgx/v5 as its connection pool | jackc (github.com/jackc) | yes |
| golang.org/x/sync | v0.24.0 | Indirect: pulled in for synchronization primitives used by the modules above | the Go project | no |
| golang.org/x/sys | v0.49.0 | Indirect: pulled in by golang.org/x/crypto and golang.org/x/term for OS-level calls | the Go project | no |
| golang.org/x/text | v0.43.0 | Indirect: pulled in for text handling used by the modules above | the Go project | no |

## Notes

- Go standard library is used first; the three direct modules above are the only outside Go modules allowed (repo rule in CLAUDE.md).
- No dependency may be added by a coder; if a task truly needs another, go.mod is edited and the reason stated to the lane.
- Versions marked "to check" in the platform table are updated when the component version is pinned by the lane.
