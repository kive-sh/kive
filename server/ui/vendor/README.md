# Vendored UI assets

- `plot.min.js` — [Observable Plot](https://observablehq.com/plot/) v0.6.17 (ISC) bundled with [D3.js](https://d3js.org/) v7.9.0 (ISC/BSD-3-Clause) for Observe Markdown dashboards.
  Do not load chart libraries from a CDN in first-party UI.
  Authors use `Plot` from the dashboard stdlib; they do not import D3.

To regenerate:

```bash
cd /tmp && rm -rf plot-vendor && mkdir plot-vendor && cd plot-vendor
npm init -y
npm install @observablehq/plot esbuild
printf '%s\n' 'export * from "@observablehq/plot";' > entry.js
npx esbuild entry.js --bundle --format=esm --minify --outfile=/path/to/kive/server/ui/vendor/plot.min.js
```
