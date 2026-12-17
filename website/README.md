# Dastur website

The landing page (`src/landing.html`) and the documentation, which is rendered from the markdown already in this repository (see `DOCS` in `build.mjs`). Nothing is copied by hand, so the site cannot drift from the docs.

```bash
cd website
npm install
npm run build      # writes dist/
npm run preview    # local Cloudflare Pages emulation
```

## Publishing on Cloudflare Pages

1. Nothing to create by hand: the workflow creates the Pages project and attaches `dastur.dev` on its first run.
2. Add the repository secrets `CLOUDFLARE_API_TOKEN` (Account, Cloudflare Pages, Edit) and `CLOUDFLARE_ACCOUNT_ID` (a secret or a variable). `.github/workflows/website.yml` then deploys on every push to `main` that touches the site or the docs.
3. Add `dastur.dev` as a Custom domain on the Pages project. If the zone is on Cloudflare, DNS is set up for you; otherwise add the nameservers Cloudflare gives you at the registrar.
4. Optional: redirect `www.dastur.dev` to `dastur.dev` with a Bulk Redirect or a Redirect Rule.

Security headers and the strict content security policy are in `public/_headers`. The pages use no inline script or style, so keep it that way.

