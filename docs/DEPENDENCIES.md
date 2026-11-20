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
| golang.org/x/sys | v0.49.0 | Pulled in by golang.org/x/crypto and golang.org/x/term; used directly (windows/svc) since 2026-11-20 so the installed server answers the Windows service manager and runs under its own account (Nicky's approval, 2026-11-20) | the Go project | no |
| golang.org/x/text | v0.43.0 | Indirect: pulled in for text handling used by the modules above | the Go project | no |
| github.com/wailsapp/wails/v3 | v3.0.0 | The desktop client framework (Nicky's pick, 2026-10-31: "Wails desktop app from the start"; added 2026-11-05); used only by client/ | wailsapp (github.com/wailsapp) | yes |
| github.com/adrg/xdg | v0.5.3 | Indirect: pulled in by wails/v3 for standard user folders | adrg (github.com/adrg) | no |
| github.com/coder/websocket | v1.8.14 | Indirect: pulled in by wails/v3 | coder (github.com/coder) | no |
| github.com/go-ole/go-ole | v1.3.0 | Indirect: pulled in by wails/v3 for Windows COM calls (WebView2) | go-ole (github.com/go-ole) | no |
| github.com/godbus/dbus/v5 | v5.2.2 | Indirect: pulled in by wails/v3 (Linux desktop bus; not used on Windows) | godbus (github.com/godbus) | no |
| github.com/mattn/go-colorable | v0.1.14 | Indirect: pulled in by wails/v3 | mattn (github.com/mattn) | no |
| github.com/mattn/go-isatty | v0.0.20 | Indirect: pulled in by wails/v3 | mattn (github.com/mattn) | no |
| github.com/go-webauthn/webauthn | v0.18.2 | Security-key (FIDO2) login, decision D5 (Nicky's pick, 2026-11-19); verifying WebAuthn needs CBOR and COSE parsing the standard library lacks, and login crypto is never home-written | go-webauthn (github.com/go-webauthn) | no |
| github.com/go-webauthn/x | v0.3.1 | Indirect: pulled in by go-webauthn/webauthn | go-webauthn (github.com/go-webauthn) | no |
| github.com/fxamacker/cbor/v2 | v2.9.4 | Indirect: pulled in by go-webauthn/webauthn to parse CBOR | fxamacker (github.com/fxamacker) | no |
| github.com/x448/float16 | v0.8.4 | Indirect: pulled in by fxamacker/cbor | x448 (github.com/x448) | no |
| github.com/go-viper/mapstructure/v2 | v2.5.0 | Indirect: pulled in by go-webauthn/webauthn | go-viper (github.com/go-viper) | no |
| github.com/golang-jwt/jwt/v5 | v5.3.1 | Indirect: pulled in by go-webauthn/webauthn (FIDO metadata service, not called with attestation "none") | golang-jwt (github.com/golang-jwt) | no |
| github.com/google/go-tpm | v0.9.8 | Indirect: pulled in by go-webauthn/webauthn (TPM attestation format, not called with attestation "none") | google (github.com/google) | no |
| github.com/google/uuid | v1.6.0 | Indirect: pulled in by go-webauthn/webauthn | google (github.com/google) | no |
| github.com/tinylib/msgp | v1.6.4 | Indirect: pulled in by go-webauthn/webauthn | tinylib (github.com/tinylib) | no |
| github.com/philhofer/fwd | v1.2.0 | Indirect: pulled in by tinylib/msgp | philhofer (github.com/philhofer) | no |
| go.yaml.in/yaml/v3 | v3.0.5 | Indirect: pulled in by go-webauthn/webauthn | to check | no |

## Notes

- Go standard library is used first; the five direct modules above (pgx/v5, x/crypto, x/term, wails/v3, go-webauthn/webauthn) are the only outside Go modules allowed (repo rule in CLAUDE.md).
- Versions of the go-webauthn rows are from its v0.18.2 go.mod as resolved on 2026-11-19; the lane rechecks them against this repo's go.mod after the module is added and corrects any row that differs.
- No dependency may be added by a coder; if a task truly needs another, go.mod is edited and the reason stated to the lane.
- Versions marked "to check" in the platform table are updated when the component version is pinned by the lane.
