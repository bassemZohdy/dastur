# Dastur website

The landing page (`src/landing.html`) and the documentation, which is rendered from the markdown already in this repository (see `DOCS` in `build.mjs`). Nothing is copied by hand, so the site cannot drift from the docs.

```bash
cd website
npm install
npm run build      # writes dist/
npm run preview    # local Cloudflare Pages emulation
```

## Publishing on Cloudflare Pages

Deploys run from `.github/workflows/website.yml` on every push to `main` that touches the site or the docs. It creates the `dastur` Pages project on first run, deploys, attaches `dastur.dev`, and smoke-tests both addresses.

Setup, done once:

1. Repository secret `CLOUDFLARE_API_TOKEN` with permission Account, Cloudflare Pages, Edit. Keep it a secret, not a variable.
2. `CLOUDFLARE_ACCOUNT_ID`, as a secret or a variable.
3. DNS in the `dastur.dev` zone: `CNAME @` and `CNAME www`, both to `dastur.pages.dev`, proxied. These exist now and are managed in Cloudflare, not by the workflow. If they are ever lost, add them in the dashboard.
4. Optional: redirect `www.dastur.dev` to `dastur.dev` with a Redirect Rule, and attach `www.dastur.dev` as a custom domain on the Pages project.

Security headers and the strict content security policy are in `public/_headers`. The pages use no inline script or style, so keep it that way.

