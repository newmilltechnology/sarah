# Module contract

Draft, from architecture audit v1 R5; Nicky approves changes.

- Decision order: the core decision first (`internal/authz` via `internal/guard`), the module's own permission table second, the store last.
- Visibility: a hidden or missing object is `not_found`; a visible object the actor may not change is `forbidden`.
- Modules call `internal/guard` for the tenant guard, policy load, decision, audit outcome and error mapping. They do not write their own copy of that spine.
- Ids are parsed with `internal/ids` and only in lower-case canonical form.
- Modules never write core tables.
