Harden `rigd` HTTP redirect/URL handling, Companion TCP and CLI untrusted text output, and the native HTTP/SSE operator panel in `github.com/bdkaizer/staged` (Track #3 security hardening).

### Requirements

1. **`internal/transport/rigd` (`types.go`, `client.go`):**
   - Export sentinel `var ErrRedirectNotAllowed = errors.New("rigd: http redirects are not permitted")`.
   - Reject HTTP 3xx redirects across all internal HTTP clients (`httpClient`, `sseClient`, `longOpClient`), including clients injected via `WithHTTPClient` (clone and set `CheckRedirect` if nil), returning `ErrRedirectNotAllowed` so redirect targets are never contacted.
   - Tighten `NewClient(baseURL, ...)` URL validation: reject URLs containing userinfo (`parsed.User != nil`), query strings (`parsed.RawQuery != ""`), or fragments (`parsed.Fragment != ""`) with `ErrInvalidBaseURL`.
   - Sanitize and bound untrusted remote strings: escape control chars (`\n`, `\r`, `\t` → space, `<0x20`, `0x7f`, `0x80..0x9f`) and bound length in `decodeAPIErrorBytes` (`APIError.Code` and `APIError.Message`, keeping `APIError.Error()` bounded `<= 700` bytes with no raw `\r`, `\n`, or `\x1b`) and in `Client.NewCameraUnit` fallback names from `caps.RigName` / `caps.Service`.

2. **`internal/surface/middlecontrol` (`server.go`):**
   - Sanitize error strings formatted into TCP `ERR <CODE> <msg>` replies so untrusted downstream errors cannot inject raw `\r`, `\n`, or `\x1b` control characters (preventing TCP line framing injection) and keep the full reply bounded (`<= 600` bytes).

3. **`internal/surface/native` (`surface.go`, `http.go`):**
   - Add unexported fields `maxSSE int64` (default e.g. `64` when `<= 0`) and `bodyReadTimeout time.Duration` (default e.g. `10s` when `<= 0`) plus atomic active SSE counter on `Surface` so tests in `package native` can tune `surf.maxSSE` and `surf.bodyReadTimeout`.
   - Enforce security headers on `GET /` (and responses): `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, and `Content-Security-Policy` containing `frame-ancestors 'none'`.
   - In `panelHTML`, fix cue button `onclick` escaping so it does NOT interpolate raw `'/api/cues/' + encodeURIComponent(c.id)` inside a single-quoted `onclick` attribute (wrap appropriately with `esc(...)` or safe DOM/data-attribute handling).
   - Reject cross-origin `GET /api/events` SSE requests (`Sec-Fetch-Site: cross-site` or cross-origin `Origin` header) with `403 Forbidden`, and reject cross-origin mutating requests (`POST`/`PUT`) with `403 Forbidden` (e.g. via `http.NewCrossOriginProtection()`).
   - Enforce the `maxSSE` concurrent SSE subscriber cap, returning `503 Service Unavailable` when full and releasing the slot cleanly on disconnect.
   - Enforce `bodyReadTimeout` (via `http.ResponseController.SetReadDeadline`) when reading request bodies on `POST`/`PUT` endpoints, returning `408 Request Timeout` promptly on stalled slow-body uploads.

4. **`cmd/staged` (`config.go`, `main.go`) & `cmd/stagesim` (`main.go`):**
   - Tighten `cmd/staged` `Config.Validate()` unit URL validation to also reject userinfo, query strings, and fragments with `rigd.ErrInvalidBaseURL`.
   - Sanitize remote rig names, scene names, URLs, and error strings written to stdout/stderr so raw ANSI/BEL (`\x1b`, `\x07`) sequences never leak into terminal logs.
   - When `http_listen` starts with `:` (wildcard bind), log explicitly:
     `staged: native HTTP panel listening on all interfaces (%s; local URL http://127.0.0.1%s)\n`
   - Update `cmd/stagesim` `--http` flag help example to loopback `127.0.0.1:11582` and similarly warn on wildcard binds / sanitize untrusted output.

### Constraints
- Preserve `internal/unit` zero-OS/zero-wire purity and all existing `staged` tests.
- Write thorough `-race` tests covering redirects, URL validation, error/log sanitization, TCP framing injection, security headers, cross-origin rejection, SSE cap, and slow-body 408 timeout.
