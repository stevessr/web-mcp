# Bundled noVNC viewer

`rfb.js` contains the browser-side noVNC RFB runtime, version 1.7.0.
It is distributed under the upstream license terms attached in this directory;
the embedded pako code retains its own notice. No upstream source files were modified.

Corresponding source: [noVNC v1.7.0 at commit 63107bd06d9e1f6136ff21aeda8cd62cbf0d433e](https://github.com/novnc/noVNC/tree/63107bd06d9e1f6136ff21aeda8cd62cbf0d433e).

From the root of that exact source checkout, rebuild with:

```sh
npm exec --yes --package=esbuild@0.25.12 -- esbuild core/rfb.js --bundle --format=esm --platform=browser --target=es2022 --minify --legal-comments=linked --outfile=rfb.js
```

The browser loads only the bundled, locally served module. Rebuilding is not a
requirement for normal usage or for building Web-MCP.
