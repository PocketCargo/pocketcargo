# Deploying the standalone UI

PocketCargo ships the backend executable and UI separately. Download matching
versions from the same release. The backend can serve the management UI
same-origin when `POCKETCARGO_UI_DIR` points to the extracted UI directory
(the installer configures `/var/lib/pocketcargo/ui` and sets the runtime
`pc-config.js` API address to empty so requests go to the same origin). The
standalone static-hosting path below remains supported for separate domains.

1. Extract `pocketcargo-ui-<version>.zip`.
2. Edit `pc-config.js` before uploading:

   ```js
   window.POCKETCARGO_CONFIG = { apiBaseURL: "https://pc.example.com" };
   ```

3. Upload the extracted **contents**, including `index.html`, `_app/` and
   `pc-config.js`, to Cloudflare Pages (Direct Upload) or another static host.
   No Node.js runtime or rebuilding is required.
4. Open the UI URL and sign in with the account on your own PC backend.

For a shared origin with an existing API reverse proxy, leave `apiBaseURL` empty.
For separate origins, use an HTTPS backend URL reachable from the browser and
allow the UI origin in the backend's CORS configuration (`serve --origins`).
The browser makes API requests directly to your backend. Do not put passwords,
provider tokens, SSH keys or S3 credentials into this public JavaScript file.

The UI is a client-rendered SPA. Cloudflare Pages serves unknown paths through
`index.html` when there is no top-level `404.html`. On other hosts configure a
fallback so reloading `/instances/<id>` works. For example, Caddy:

```caddyfile
ui.example.com {
    root * /srv/pocketcargo-ui
    try_files {path} /index.html
    file_server
    @config path /pc-config.js
    header @config Cache-Control "no-store"
}
```

Ensure `pc-config.js` is refreshed when changing the backend address. Keep UI and
backend releases matched, and deploy the whole archive when upgrading. The zip
contains public browser assets only; your PC database stays on the backend host.

For frontend development, use `npm ci && npm run dev`. To build the distributable
assets, run `npm run build`; the output is `frontend/build/`. `VITE_PB_URL` remains
available as a build-time fallback, but release archives use the editable runtime
configuration so each operator can reuse the same package.
