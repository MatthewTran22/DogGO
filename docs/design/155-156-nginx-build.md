# DogGO static asset headers · #155 and #156

Handoff for 6.2 Sol on `ernest/155-156`. Implement both fixes in one PR.
Edit only `nginx/nginx.conf` and `nginx/nginx.local.conf` for the implementation.
Leave Git operations and deployment to the user.

## Progress

- [x] Capture baseline headers for a real JS bundle and the poster.
- [x] Restore inherited headers on hashed assets in both configs (#156).
- [x] Cache root-level public media for seven days in both configs (#155).
- [x] Validate both configs and run the Go configuration tests.
- [x] Check the response matrix below and report results or blockers.

## #156 · Restore security headers

The `add_header` inside `location /assets/` disables inheritance of the
server's security headers. Move the conditional cache header up one level.
In each config, add this beside the existing `$monitor_page_robots` map,
outside the server blocks.

```nginx
map $uri $asset_cache_control {
    default "";
    ~^/assets/ "public, immutable";
}
```

In the SPA server's header group (HTTPS in production, HTTP locally), add
the following line. An empty value omits this header on other routes.

```nginx
add_header Cache-Control $asset_cache_control;
```

Remove only `add_header Cache-Control "public, immutable";` from
`location /assets/`. Keep `expires 1y;` for the max-age and keep
`try_files $uri =404;`. Omit `always` on the cache header so missing
assets do not get immutable caching. Keep existing security headers,
including production-only HSTS, and the monitor page policy unchanged.

## #155 · Cache public media

Files in `frontend/public` currently fall through to the SPA handler without
an explicit cache lifetime. Add this sibling location after `/assets/`.

```nginx
location ~* ^/[^/]+\.(webp|webm|mp4|png|ico)$ {
    expires 7d;
    try_files $uri =404;
}
```

The single path segment matches the current public media layout. A broad
extension regex could override the one-year policy under `/assets/` or
intercept API routes. Use `expires` alone to retain inherited headers.
Replacing media under the same filename can leave visitors with the old
version for seven days. Rename the file for immediate refreshes.

## Verification

Use DogGO's OpenResty image with built frontend files. Compose mounts
`nginx.local.conf` over the production config. Validate production separately
in a disposable container with temporary TLS files at the configured paths.
Run `openresty -t` in each environment and reload or recreate the test
containers before checking responses. Do not touch live services.

```sh
(cd backend_go && go test ./tests/config -count=1)
curl -sSI http://localhost/doggo-bell-poster.webp
curl -sSI http://localhost/assets/missing.js
```

The Go parity test skips header and expiry directives. Use HTTP checks on
both configs with real filenames from the built bundle. Read multiple
`Cache-Control` fields together.

| Request | Expected result |
| --- | --- |
| Real JS and CSS under `/assets/` | 200, max-age=31536000, public, immutable |
| Poster, mascot, favicon, WebM and MP4 | 200, max-age=604800, no immutable |
| Existing file requested with a query string | Same policy as the bare URL |
| Missing JS under `/assets/` and missing root PNG | 404, no long-lived caching or SPA HTML fallback |
| `/`, `/dashboard`, `/monitor/<uuid>`, `/api/monitors` | No new static cache policy, same routing as baseline |

Confirm JS, CSS, media and static 404 responses carry CSP, nosniff,
X-Frame-Options and Referrer-Policy. Expect HSTS only over production HTTPS.
Report which environments were exercised and any checks left unverified.

### Results

- The baseline JS bundle had one-year immutable caching and lacked the browser
  security headers. The baseline poster had no explicit cache policy.
- `openresty -t` passed for both configs. The response matrix passed 21 cases
  for local HTTP and 22 for production HTTPS, including the HTTP redirect.
  Tests used the repository OpenResty image, built frontend files, and temporary
  TLS certificates. The API cases verified proxy routing against a stub upstream.
- `go test ./tests/config -count=1` passed.
